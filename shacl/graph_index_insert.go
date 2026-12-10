package shacl

// insert adds one triple to the indexes unless they already hold it. It is
// not safe against concurrent readers, like Graph.Add itself.
func (idx *graphIndexes) insert(s, p, o Term) {
	sk, pk, ok := indexKey(s), indexKey(p), indexKey(o)
	sp := idx.spo[sk]
	if sp == nil {
		sp = make(map[ikey][]Term)
		idx.spo[sk] = sp
	}
	for _, have := range sp[pk] {
		if indexKey(have) == ok {
			return
		}
	}
	sp[pk] = append(sp[pk], o)
	idx.n++
	po := idx.pos[pk]
	if po == nil {
		po = make(map[ikey][]Term)
		idx.pos[pk] = po
	}
	po[ok] = append(po[ok], s)
	idx.p[pk] = append(idx.p[pk], Triple{Subject: s, Predicate: p, Object: o})
}
