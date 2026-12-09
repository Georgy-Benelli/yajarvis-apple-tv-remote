package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

type aliasFlow struct {
	host, step, target string
	menu               appMenu
	allowed            map[string]string
}

func (p *plugin) loadAliasesLocked() {
	b, e := os.ReadFile("app-aliases.json")
	if e != nil {
		return
	}
	var all map[string]map[string]string
	if json.Unmarshal(b, &all) == nil {
		if saved, ok := all[strings.TrimSpace(p.ip)]; ok {
			p.defaults = saved
		}
	}
}
func (p *plugin) saveAliases(entries map[string]string) error {
	all := map[string]map[string]string{}
	if b, e := os.ReadFile("app-aliases.json"); e == nil {
		if e = json.Unmarshal(b, &all); e != nil {
			return e
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	if all == nil {
		all = map[string]map[string]string{}
	}
	all[p.host()] = entries
	b, e := json.Marshal(all)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(".", ".aliases-")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if _, e = f.Write(b); e != nil {
		f.Close()
		return e
	}
	if e = f.Sync(); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = os.Rename(name, "app-aliases.json"); e != nil {
		return e
	}
	p.mu.Lock()
	p.defaults = entries
	p.mu.Unlock()
	return nil
}
func (p *plugin) aliasAction(action, step, value string, call bridgeCall) obj {
	host := p.host()
	if !local(host) {
		return note("Сначала сохраните IP Raspberry Pi.")
	}
	p.mu.RLock()
	entries := map[string]string{}
	for k, v := range p.defaults {
		entries[k] = v
	}
	p.mu.RUnlock()
	if action == "aliases" {
		keys := []string{}
		for k := range entries {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if len(keys) == 0 {
			return note("Голосовые имена пока не добавлены. Нажмите «Добавить голосовое имя».")
		}
		s := "Команда: «Открой …». Имена: " + strings.Join(keys, ", ")
		if len([]rune(s)) > 470 {
			s = string([]rune(s)[:470]) + "…"
		}
		return note(s)
	}
	f := &p.aliases
	if step != "" && (f.host != host || f.step != step) {
		return note("Окно устарело. Откройте настройку голосового имени заново.")
	}
	if action == "alias-remove" {
		if step == "" {
			keys := []string{}
			for k := range entries {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			if len(keys) == 0 {
				return note("Список пуст.")
			}
			*f = aliasFlow{host: host, step: stepID("remove"), allowed: map[string]string{}}
			opts := []obj{}
			for i, k := range keys {
				if i >= 100 {
					break
				}
				id := fmt.Sprint(i)
				f.allowed[id] = k
				opts = append(opts, obj{"value": id, "label": k})
			}
			return obj{"prompt": obj{"type": "select", "step": f.step, "label": "Удалить голосовое имя", "options": opts}}
		}
		if !strings.HasPrefix(step, "remove-") {
			return note("Неверный шаг.")
		}
		k, ok := f.allowed[value]
		if !ok {
			return note("Имени нет в списке.")
		}
		delete(entries, k)
		if e := p.saveAliases(entries); e != nil {
			return note("Не удалось сохранить имена.")
		}
		*f = aliasFlow{}
		return note("Голосовое имя удалено.")
	}
	if action != "alias-add" {
		return note("Неизвестное действие.")
	}
	if step != "" && strings.HasPrefix(step, "alias-name-") {
		key := foldedName(value)
		if key == "" || len([]rune(key)) > 100 {
			return obj{"message": "Введите имя длиной от 1 до 100 символов.", "prompt": obj{"type": "text", "step": f.step, "label": "Как называть приложение голосом"}}
		}
		if _, exists := entries[key]; exists {
			return note("Такое имя уже существует. Сначала удалите его или добавьте другое.")
		}
		if len(entries) >= 100 {
			return note("Достигнут предел: 100 голосовых имён.")
		}
		entries[key] = f.target
		if e := p.saveAliases(entries); e != nil {
			return note("Не удалось сохранить имя.")
		}
		*f = aliasFlow{}
		return note("Сохранено. Скажите: «Джарвис, открой " + key + "».")
	}
	if step == "" {
		*f = aliasFlow{host: host}
	} else if !strings.HasPrefix(step, "apps-") {
		return note("Неверный шаг.")
	}
	if step != "" {
		if id, ok := f.menu.allowed[value]; ok {
			f.target = id
			f.step = stepID("alias-name")
			return obj{"prompt": obj{"type": "text", "step": f.step, "label": "Как называть приложение голосом"}}
		}
	}
	if step != "" && value != "next" && value != "prev" {
		return note("Выберите приложение из списка.")
	}
	result := f.menu.handle(context.Background(), host, step, value, call)
	f.step = f.menu.step
	if result["prompt"] != nil {
		result["message"] = "Выберите приложение для голосовой команды. Запускать его сейчас не будем."
	}
	return result
}
