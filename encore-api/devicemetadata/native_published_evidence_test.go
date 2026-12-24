package devicemetadata

import "testing"

func TestPublishedWindow(t *testing.T) {
	const base = "start=2026-12-23T11:00:00Z&end=2026-12-24T11:00:00Z&keys=temp"
	if w, e := parseEvidenceWindow(base); e != nil || w.Limit != 100 {
		t.Fatal(w, e)
	}
	for _, suffix := range []string{",temp", "&keys=other", "&tenant=a", "&limit=201", "&limit=0", "&start=x", ",a,b,c,d,e,f,g,h"} {
		if _, e := parseEvidenceWindow(base + suffix); e == nil {
			t.Error(suffix)
		}
	}
}
