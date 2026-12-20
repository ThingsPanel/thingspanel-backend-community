package main

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"time"
)

// Only one lifecycle request runs at a time. Keep its last stage separately
// from the routing registry so that observers need neither its lock nor secrets.
type progress struct {
	ID        string `json:"pluginId"`
	Version   string `json:"pluginVersion"`
	Stage     string `json:"stage"`
	UpdatedAt int64  `json:"updatedAt"`
}

func (m *manager) progress() progress {
	var p progress
	b, err := os.ReadFile(filepath.Join(m.state, "progress.json"))
	if err == nil && json.Unmarshal(b, &p) == nil {
		return p
	}
	return progress{}
}
func (m *manager) mark(p progress, stage string) {
	p.Stage = stage
	p.UpdatedAt = time.Now().Unix()
	f, err := os.CreateTemp(m.state, ".progress-")
	if err != nil {
		log.Print("cannot open notification progress file")
		return
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(p)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil || os.Rename(f.Name(), filepath.Join(m.state, "progress.json")) != nil {
		log.Print("cannot persist notification progress")
	}
}
func (m *manager) interruptProgress() {
	p := m.progress()
	switch p.Stage {
	case "verifying", "starting", "removing":
		m.mark(p, "interrupted")
	}
}
