package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

var remoteButtons = map[string]string{
	"up": "up", "down": "down", "left": "left", "right": "right", "select": "select",
	"back": "menu", "home": "home", "play-pause": "play_pause",
}

type appMenu struct {
	host, step string
	page       int
	allowed    map[string]string
	more       bool
}

func (m *appMenu) handle(ctx context.Context, host, step, value string, call bridgeCall) obj {
	page := 0
	if step != "" {
		if m.step != step || m.host != host {
			return note("Список устарел. Нажмите «Приложения» ещё раз.")
		}
		switch {
		case value == "next" && m.more:
			page = m.page + 1
		case value == "prev" && m.page > 0:
			page = m.page - 1
		default:
			id, ok := m.allowed[value]
			if !ok {
				return note("Приложения нет в этом списке. Повторите поиск.")
			}
			*m = appMenu{}
			out, e := call(ctx, host, obj{"op": "remote", "action": "launch", "app": id})
			if e != nil {
				return note(e.Error())
			}
			return note(fmt.Sprint(out["message"]))
		}
	}
	*m = appMenu{}
	out, e := call(ctx, host, obj{"op": "remote", "action": "apps", "page": page})
	if e != nil {
		return note(e.Error())
	}
	apps, ok := out["apps"].([]any)
	if !ok {
		return note("Обновите службу на Raspberry Pi по инструкции в описании.")
	}
	m.host = host
	m.page = page
	m.step = stepID("apps")
	m.allowed = map[string]string{}
	m.more, _ = out["more"].(bool)
	options := []obj{}
	for _, a := range apps {
		item, _ := a.(obj)
		id, _ := item["id"].(string)
		name, _ := item["name"].(string)
		if id == "" || name == "" {
			continue
		}
		key := fmt.Sprintf("app-%d", len(options))
		m.allowed[key] = id
		label := []rune(name)
		if len(label) > 120 {
			label = label[:120]
		}
		options = append(options, obj{"value": key, "label": string(label)})
	}
	if page > 0 {
		options = append(options, obj{"value": "prev", "label": "← Предыдущая страница"})
	}
	if m.more {
		options = append(options, obj{"value": "next", "label": "Следующая страница →"})
	}
	if len(options) == 0 {
		return note("Приставка вернула пустой список приложений.")
	}
	return obj{"message": "Выберите приложение и нажмите «Продолжить», чтобы открыть его на Apple TV.", "prompt": obj{"type": "select", "step": m.step, "label": "Установленные приложения", "options": options}}
}

// This catalogue only reads installed apps. Its values are bundle identifiers,
// independent of the temporary selections used by the launch menu.
func defaultOptions(ctx context.Context, host, step string, call bridgeCall) obj {
	page := 0
	if step != "" {
		n, ok := strings.CutPrefix(step, "page-")
		parsed, err := strconv.Atoi(n)
		if !ok || err != nil || parsed < 1 || parsed > 999 {
			return note("Неизвестная страница списка приложений.")
		}
		page = parsed
	}
	out, err := call(ctx, host, obj{"op": "remote", "action": "apps", "page": page})
	if err != nil {
		return note(err.Error())
	}
	items, _ := out["apps"].([]any)
	options := []obj{}
	for _, raw := range items {
		app, _ := raw.(obj)
		id, _ := app["id"].(string)
		label, _ := app["name"].(string)
		if id == "" || label == "" {
			continue
		}
		runes := []rune(label)
		if len(runes) > 120 {
			label = string(runes[:120])
		}
		options = append(options, obj{"value": id, "label": label})
	}
	if len(options) == 0 {
		return note("Приставка вернула пустой список приложений.")
	}
	next := "done"
	if more, _ := out["more"].(bool); more {
		next = fmt.Sprintf("page-%d", page+1)
	}
	return obj{"message": "", "prompt": obj{"type": "select", "step": next, "label": "Установленные приложения", "options": options}}
}
