package store

import "testing"

func TestLinkEdges(t *testing.T) {
	last := ""
	for i, edge := range []string{"clear", "qualified", "qualified", "clear", "clear", "qualified"} {
		ok := allowLinkEdge(last, edge)
		if ok != (i%2 == 1) {
			t.Fatalf("edge %d: %s -> %s", i, last, edge)
		}
		if ok {
			last = edge
		}
	}
}
