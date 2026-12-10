package jsonld

import (
	"testing"
	"time"

	"github.com/piprate/json-gold/ld"
)

type panickyLoader struct {
	calls int
}

func (l *panickyLoader) LoadDocument(u string) (*ld.RemoteDocument, error) {
	l.calls++
	if l.calls == 1 {
		panic("loader blew up")
	}
	return &ld.RemoteDocument{DocumentURL: u, Document: map[string]any{}}, nil
}

// A panicking wrapped loader must not leave an entry whose done channel is
// never closed: the next LoadDocument of that URL used to block forever.
func TestCachingDocumentLoaderSurvivesPanic(t *testing.T) {
	l := NewCachingDocumentLoader(&panickyLoader{})

	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed; it must reach the caller")
			}
		}()
		_, _ = l.LoadDocument("http://example.org/ctx")
	}()

	done := make(chan error, 1)
	go func() {
		_, err := l.LoadDocument("http://example.org/ctx")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("second load: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("LoadDocument blocks forever after the loader panicked")
	}
}
