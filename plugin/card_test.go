package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestCardPairing(t *testing.T) {
	var f cardFlow
	calls := []string{}
	call := func(_ context.Context, _ string, r obj) (obj, error) {
		op := r["op"].(string)
		calls = append(calls, op)
		switch op {
		case "scan":
			return obj{"devices": []any{obj{"id": "one", "name": "First"}, obj{"id": "two", "name": "Second"}}}, nil
		case "pair":
			if r["id"] != "two" {
				t.Fatal("wrong selection")
			}
			return note("PIN"), nil
		case "finish":
			if r["pin"] != "0123" {
				t.Fatal("PIN changed")
			}
			return note("ok"), nil
		}
		t.Fatal(op)
		return nil, nil
	}
	run := func(step, value string) obj {
		data, _ := json.Marshal(obj{"action": "pair", "step": step, "value": value})
		return f.handle(data, "test", call)
	}
	first := run("", "")["prompt"].(obj)
	selectStep := first["step"].(string)
	if len(first["options"].([]obj)) != 2 {
		t.Fatal(first)
	}
	pin := run(selectStep, "two")["prompt"].(obj)
	if pin["type"] != "password" {
		t.Fatal(pin)
	}
	if run(selectStep, "one")["prompt"] != nil {
		t.Fatal("accepted stale prompt")
	}
	if run(pin["step"].(string), "x")["prompt"] == nil {
		t.Fatal("missing retry")
	}
	if run(pin["step"].(string), "0123")["message"] != "ok" || len(calls) != 3 {
		t.Fatal(calls)
	}
}

func TestAppsLaunchByIdentifierAndRejectStaleSelection(t *testing.T) {
	var f cardFlow
	sends := 0
	call := func(_ context.Context, _ string, r obj) (obj, error) {
		switch r["action"] {
		case "apps":
			if r["page"] == 0 {
				return obj{"apps": []any{obj{"id": "one", "name": "Movie"}}, "more": true}, nil
			}
			return obj{"apps": []any{obj{"id": "com.other.player", "name": "Movie"}}}, nil
		case "launch":
			if r["app"] != "com.other.player" {
				t.Fatalf("wrong app: %v", r)
			}
			sends++
			return note("opened"), nil
		default:
			t.Fatalf("unexpected request %v", r)
			return nil, nil
		}
	}
	run := func(step, value string) obj {
		raw, _ := json.Marshal(obj{"action": "apps", "step": step, "value": value})
		return f.handle(raw, "home", call)
	}
	first := run("", "")["prompt"].(obj)
	next := run(first["step"].(string), "next")["prompt"].(obj)
	run(first["step"].(string), "app-0")
	if sends != 0 {
		t.Fatal("stale form launched")
	}
	if got := run(next["step"].(string), "app-0"); got["message"] != "opened" || sends != 1 {
		t.Fatal(got)
	}
}

func TestDefaultOptionsOnlyListsAndReturnsStableIDs(t *testing.T) {
	var p plugin
	var calls int
	call := func(_ context.Context, _ string, r obj) (obj, error) {
		if r["action"] != "apps" || r["page"] != calls {
			t.Fatal(r)
		}
		calls++
		return obj{"apps": []any{obj{"id": "tv.example.kino", "name": "Кино"}}, "more": calls == 1}, nil
	}
	for _, step := range []string{"", "page-1"} {
		req, _ := json.Marshal(obj{"action": "default-options", "step": step})
		prompt := p.connection.handle(req, "pi", call)["prompt"].(obj)
		if (step == "" && prompt["step"] != "page-1") || (step != "" && prompt["step"] != "done") || prompt["options"].([]obj)[0]["value"] != "tv.example.kino" {
			t.Fatal(prompt)
		}
	}
	p.configure(obj{"default_apps": []any{obj{"target": "tv.example.kino", "label": "Кино", "alias": "домашнее кино"}, obj{"target": "tv.yt", "label": "YouTube"}}})
	for phrase, want := range map[string]string{"открой домашнее кино": "tv.example.kino", "открой кино": "tv.example.kino", "запусти домашнее кино на Apple TV": "tv.example.kino", "открой ютуб": "tv.yt"} {
		if got := command(phrase, p.defaults); got["app"] != want {
			t.Fatal(got)
		}
	}
}

func TestCardStatusReadsCurrentPairingWithoutScanning(t *testing.T) {
	var flow cardFlow
	for _, test := range []struct{ paired, message string }{
		{"Спальня", "Привязана Apple TV «Спальня»."},
		{"", "Apple TV ещё не привязана. Нажмите «Подключить Apple TV»."},
	} {
		calls := 0
		result := flow.handle(json.RawMessage(`{"action":"status"}`), "pi", func(_ context.Context, _ string, request obj) (obj, error) {
			calls++
			if request["op"] != "status" {
				t.Fatalf("unexpected operation: %v", request)
			}
			return obj{"paired": test.paired}, nil
		})
		if calls != 1 || result["message"] != test.message || result["prompt"] != nil {
			t.Fatalf("unexpected status: %v", result)
		}
	}
}
