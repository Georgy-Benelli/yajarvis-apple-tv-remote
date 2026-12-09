package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestAliasFlowPersistsWithoutLaunching(t *testing.T) {
	cwd, _ := os.Getwd()
	os.Chdir(t.TempDir())
	defer os.Chdir(cwd)
	p := new(plugin)
	p.configure(obj{"pi": "192.168.10.2", "default_apps": []any{obj{"label": "old", "target": "old.bundle"}}})
	call := func(_ context.Context, _ string, r obj) (obj, error) {
		if r["action"] != "apps" {
			t.Fatal("unexpected playback", r)
		}
		return obj{"apps": []any{obj{"id": "tv.bundle", "name": "TV App"}}, "more": false}, nil
	}
	first := p.aliasAction("alias-add", "", "", call)
	step := first["prompt"].(obj)["step"].(string)
	next := p.aliasAction("alias-add", step, "app-0", call)
	step = next["prompt"].(obj)["step"].(string)
	if x := p.aliasAction("alias-add", step, "элизу", call); !strings.Contains(x["message"].(string), "Сохранено") {
		t.Fatal(x)
	}
	q := new(plugin)
	q.configure(obj{"pi": "192.168.10.2"})
	if q.defaults["элизу"] != "tv.bundle" || q.defaults["old"] != "old.bundle" {
		t.Fatal(q.defaults)
	}
	if x := p.aliasAction("alias-add", step, "again", call); !strings.Contains(x["message"].(string), "устарело") {
		t.Fatal(x)
	}
	q.configure(obj{"pi": "192.168.10.3"})
	if len(q.defaults) != 0 {
		t.Fatal("host leakage")
	}
	p.configure(obj{"pi": "192.168.10.2"})
	del := p.aliasAction("alias-remove", "", "", call)
	prompt := del["prompt"].(obj)
	var id string
	for _, o := range prompt["options"].([]obj) {
		if o["label"] == "элизу" {
			id = o["value"].(string)
		}
	}
	p.aliasAction("alias-remove", prompt["step"].(string), id, call)
	q.configure(obj{"pi": "192.168.10.2"})
	if _, ok := q.defaults["элизу"]; ok {
		t.Fatal("not removed")
	}
}
func TestVoiceDeclinesForeignAndReportsFailure(t *testing.T) {
	p := new(plugin)
	for _, text := range []string{"включи свет", "открой окно"} {
		b, _ := json.Marshal(obj{"text": text})
		if p.handle("voice.command", b).(obj)["status"] != "declined" {
			t.Fatal(text)
		}
	}
	b, _ := json.Marshal(obj{"text": "открой youtube на apple tv"})
	if p.handle("voice.command", b).(obj)["status"] != "failed" {
		t.Fatal("false success")
	}
}
