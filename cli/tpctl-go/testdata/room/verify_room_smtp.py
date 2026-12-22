"""Offline transport check for 'tpctl room events' JSON.
Requires Go and a local git checkout containing the pinned community revision.
Only TLS loopback SMTP is used. No service is installed or modified.
"""
import argparse
import datetime
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile

TEST_SOURCE=r'''package smtp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net/mail"
	"os"
	"strings"
	"testing"
	"time"
)

type evidence struct {
	ID, RuleID, DeviceID, EpisodeID, Kind, CreatedAt string
}

func TestRoomDelivery(t *testing.T) {
	f := startSMTP(t, true, "retry-once")
	p := newFixtureProvider("localhost:"+f.port, f.roots)
	var events []evidence
	raw, err := os.ReadFile(os.Getenv("EVENTS"))
	if err != nil || json.Unmarshal(raw, &events) != nil || len(events) != 2 {
		t.Fatal("events missing")
	}
	if events[0].Kind != "qualified" || events[1].Kind != "clear" || events[0].EpisodeID != events[1].EpisodeID || events[0].ID == events[1].ID {
		t.Fatal("bad pair")
	}
	delivered := map[string]bool{}
	for _, ev := range append(events, events...) {
		if delivered[ev.ID] {
			continue
		}
		req := smtpRequest("localhost", f.port, true)
		req.DeliveryID = ev.ID
		req.Recipient.Address = "room@local.invalid"
		req.Content.Title = "机房高温告警"
		if ev.Kind == "clear" {
			req.Content.Title = "机房温度恢复"
		}
		req.Content.Text = string(mustMarshal(ev))
		res, err := p.Send(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Outcome == "rejected" && res.Error != nil && res.Error.Retryable {
			t.Log("451 retriable failure before DATA", ev.ID)
			time.Sleep(100 * time.Millisecond)
			res, err = p.Send(context.Background(), req)
		}
		if err != nil || res.Outcome != "accepted" {
			t.Fatalf("%+v %v", res, err)
		}
		m, err := mail.ReadMessage(strings.NewReader(f.message()))
		if err != nil {
			t.Fatal(err)
		}
		subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
		if err != nil || subject != req.Content.Title || m.Header.Get("To") != "<room@local.invalid>" {
			t.Fatal("headers")
		}
		b, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, m.Body))
		if err != nil || string(b) != req.Content.Text {
			t.Fatal("content")
		}
		delivered[ev.ID] = true
		t.Log(subject, string(b))
	}
	if f.connections.Load() != 3 || f.dataCount.Load() != 2 || len(delivered) != 2 {
		t.Fatal("delivery count")
	}
	t.Log("TLS localhost, attempts 3, received 2, duplicates 0")
}
func mustMarshal(e evidence) []byte { b, _ := json.Marshal(e); return b }
'''

PIN="dec6f569002c7df2b27c3fdf2410416978efc5be"
p=argparse.ArgumentParser(description=__doc__)
p.add_argument('--repo',required=True,type=Path)
p.add_argument('--events',required=True,type=Path)
p.add_argument('--state',required=True,type=Path)
p.add_argument('--episode',required=True)
a=p.parse_args()
data=json.loads(a.events.read_bytes())
state=json.loads(a.state.read_bytes())
events=data['events']
def require(condition):
    if not condition: raise SystemExit('expected a complete, scoped, ordered alarm and recovery pair')
require(data['ok'] is True and len(events)==2)
for event,kind in zip(events,['qualified','clear']):
    require(event['kind']==kind and event['deviceId']==state['deviceId']
            and event['ruleId']==state['alarmId'] and event['episodeId']==a.episode)
    require(all(re.fullmatch(r'[a-zA-Z0-9_-]{1,128}',event[key]) for key in ('id','ruleId','deviceId','episodeId')))
times=[datetime.datetime.fromisoformat(e['createdAt'].replace('Z','+00:00')) for e in events]
require(times[1]>=times[0] and events[0]['id']!=events[1]['id'])
def git(*args):
    return subprocess.check_output(['git','-C',str(a.repo),*args])
with tempfile.TemporaryDirectory(prefix='tp-room-smtp-') as temp:
    root=Path(temp)
    paths=git('ls-tree','-r','--name-only',PIN,'notification-adapters').decode().splitlines()
    for path in paths:
        rel=Path(path).relative_to('notification-adapters')
        if str(rel)!='go.mod' and not (rel.parent.name in ('smtp','sdk') and rel.suffix=='.go'): continue
        out=root/rel
        out.parent.mkdir(exist_ok=True,parents=True)
        out.write_bytes(git('show',PIN+':'+path))
    fixture=root/'smtp/provider_test.go'
    before=fixture.read_text()
    marker='if mode == "reject-recipient" {'
    require(before.count(marker)==1)
    fixture.write_text(before.replace(marker, 'if mode == "retry-once" && f.connections.Load() == 1 { _ = send("451 temporary local failure"); return }\n'+marker))
    (root/'smtp/room_test.go').write_text(TEST_SOURCE)
    (root/'events.json').write_text(json.dumps(events))
    env={k:os.environ[k] for k in ('PATH','HOME','TMPDIR','GOROOT','GOCACHE') if k in os.environ}
    env.update(EVENTS=str(root/'events.json'),GOPROXY='off',GOWORK='off',GOTOOLCHAIN='local')
    subprocess.run(['go','test','-count=1','-run','^TestRoomDelivery$','-v','./smtp'],cwd=root,env=env,check=True)
