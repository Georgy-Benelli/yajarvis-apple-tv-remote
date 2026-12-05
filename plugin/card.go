package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

type bridgeCall func(context.Context, string, obj) (obj, error)

// Only the latest device prompt and PIN prompt can advance the pairing flow.
// A stale tab must not send its PIN to a newer pairing session.
type cardFlow struct {
	host    string
	step    string
	devices map[string]bool
	apps    appMenu
}

func stepID(prefix string) string {
	var b [8]byte
	rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}
func note(text string) obj { return obj{"message": text} }
func (f *cardFlow) handle(raw json.RawMessage, host string, call bridgeCall) obj {
	var r struct{ Action, Step, Value string }
	if json.Unmarshal(raw, &r) != nil {
		return note("Неверный запрос карточки.")
	}
	ctx := context.Background()
	if r.Action == "default-options" {
		return defaultOptions(ctx, host, r.Step, call)
	}
	if r.Action == "apps" {
		return f.apps.handle(ctx, host, r.Step, r.Value, call)
	}
	if action, ok := remoteButtons[r.Action]; ok && r.Step == "" {
		out, e := call(ctx, host, obj{"op": "remote", "action": action})
		if e != nil {
			return note(e.Error())
		}
		return note(fmt.Sprint(out["message"]))
	}
	if r.Action == "status" && r.Step == "" {
		answer, e := call(ctx, host, obj{"op": "status"})
		if e != nil {
			return note(e.Error())
		}
		name, _ := answer["paired"].(string)
		if name != "" {
			return note("Привязана Apple TV «" + name + "».")
		}
		return note("Apple TV ещё не привязана. Нажмите «Подключить Apple TV».")
	}
	if r.Action != "pair" {
		return note("Неизвестное действие.")
	}
	if r.Step == "" {
		*f = cardFlow{host: host}
		data, e := call(ctx, host, obj{"op": "scan"})
		if e != nil {
			return note(e.Error())
		}
		devices, _ := data["devices"].([]any)
		options := []obj{}
		f.devices = make(map[string]bool)
		for _, v := range devices {
			d, _ := v.(map[string]any)
			id, _ := d["id"].(string)
			name, _ := d["name"].(string)
			if id != "" && name != "" && !f.devices[id] && len(options) < 100 {
				f.devices[id] = true
				options = append(options, obj{"value": id, "label": name})
			}
		}
		if len(options) == 0 {
			return note("Raspberry Pi доступна. Приставки пока не найдены.")
		}
		f.step = stepID("device")
		return obj{"message": "Выберите приставку, на которой можно показать PIN.", "prompt": obj{"step": f.step, "type": "select", "label": "Apple TV", "options": options}}
	}
	if host != f.host || f.step != r.Step {
		return note("Это окно настройки устарело. Нажмите «Подключить Apple TV» ещё раз.")
	}
	if f.devices != nil {
		if !f.devices[r.Value] {
			return note("Приставка отсутствует в списке. Повторите поиск.")
		}
		reply, e := call(ctx, host, obj{"op": "pair", "id": r.Value})
		if e != nil {
			return note(e.Error())
		}
		f.devices = nil
		f.step = stepID("pin")
		return obj{"message": reply["message"], "prompt": obj{"step": f.step, "type": "password", "label": "PIN с экрана Apple TV"}}
	}
	if len(r.Value) != 4 || !decimal(r.Value) {
		return obj{"message": "Введите четыре цифры, включая начальные нули.", "prompt": obj{"step": f.step, "type": "password", "label": "PIN с экрана Apple TV"}}
	}
	*f = cardFlow{}
	out, e := call(ctx, host, obj{"op": "finish", "pin": r.Value})
	if e != nil {
		return note(e.Error() + " Повторите подключение.")
	}
	return note(fmt.Sprint(out["message"]))
}
func decimal(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
