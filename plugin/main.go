package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

type obj = map[string]any
type plugin struct {
	mu             sync.RWMutex
	ip             string
	defaults       map[string]string
	connection     cardFlow
	aliases        aliasFlow
	commandTool    bool
	youtubeConfirm bool
}

func (p *plugin) configure(s obj) {
	names, _ := s["default_apps"].(string)
	entries := make(map[string]string)
	for _, line := range strings.Split(names, "\n") {
		spoken, target, alias := strings.Cut(line, "=")
		if !alias {
			target = spoken
		}
		key := foldedName(spoken)
		target = strings.TrimSpace(target)
		if key != "" && target != "" {
			entries[key] = target
		}
	}
	rows, _ := s["default_apps"].([]any)
	aliases := make(map[string]string)
	for _, raw := range rows {
		row, _ := raw.(obj)
		target, _ := row["target"].(string)
		if target == "" {
			continue
		}
		label, _ := row["label"].(string)
		if key := foldedName(label); key != "" {
			entries[key] = target
		}
		alias, _ := row["alias"].(string)
		if key := foldedName(alias); key != "" {
			aliases[key] = target
		}
	}
	// A user's explicit phrase takes precedence over another app's display name.
	for key, target := range aliases {
		entries[key] = target
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ip, _ = s["pi"].(string)
	p.youtubeConfirm, _ = s["youtube_confirm"].(bool)
	p.defaults = entries
	p.loadAliasesLocked()
}

func foldedName(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func spokenAppName(key string) string {
	switch key {
	case "ютуб", "ютьюб":
		return "youtube"
	case "элиза", "элизу", "элису", "элиса", "elisa":
		return "eliza"
	}
	return key
}

// Prefer each user's exact names. Known pronunciations can only select a
// fallback when all matching names point to the same installed application.
func defaultApp(defaults map[string]string, name string) (string, bool) {
	key := foldedName(name)
	if target, ok := defaults[key]; ok {
		return target, true
	}
	pronunciation := spokenAppName(key)
	found := ""
	for candidate, target := range defaults {
		if spokenAppName(candidate) == pronunciation {
			if found != "" && found != target {
				return "", false
			}
			found = target
		}
	}
	return found, found != ""
}
func (p *plugin) host() string { p.mu.RLock(); defer p.mu.RUnlock(); return strings.TrimSpace(p.ip) }
func local(s string) bool {
	ip := net.ParseIP(s)
	return ip != nil && ip.To4() != nil && ip.IsPrivate()
}

var client = &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}

func sign(key []byte, data []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return hex.EncodeToString(mac.Sum(nil))
}
func invoke(ctx context.Context, ip string, args obj) (obj, error) {
	if !local(ip) {
		return nil, errors.New("Укажите локальный IPv4 Raspberry Pi.")
	}
	keyText, e := os.ReadFile("bridge.key")
	if e != nil {
		return nil, errors.New("Нажмите «Подключить Raspberry Pi» и введите одноразовый код из инструкции плагина.")
	}
	key, e := hex.DecodeString(strings.TrimSpace(string(keyText)))
	if e != nil || len(key) != 32 {
		return nil, errors.New("Проверьте ключ службы.")
	}
	raw, e := json.Marshal(args)
	if e != nil {
		return nil, e
	}
	var rnd [16]byte
	if _, e = rand.Read(rnd[:]); e != nil {
		return nil, e
	}
	nonce := hex.EncodeToString(rnd[:])
	stamp := fmt.Sprint(time.Now().Unix())
	req, e := http.NewRequestWithContext(ctx, "POST", "http://"+net.JoinHostPort(ip, "19844")+"/v1/apple-tv", bytes.NewReader(raw))
	if e != nil {
		return nil, e
	}
	req.Header.Set("X-ATV-Nonce", nonce)
	req.Header.Set("X-ATV-Time", stamp)
	req.Header.Set("X-ATV-Sign", sign(key, append([]byte(nonce+"."+stamp+"."), raw...)))
	r, e := client.Do(req)
	if e != nil {
		return nil, errors.New("Нет связи со службой на Raspberry Pi.")
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, errors.New("Служба отклонила подключение. Проверьте IP колонки, ключ и часы.")
	}
	b, e := io.ReadAll(io.LimitReader(r.Body, 32769))
	if e != nil || len(b) > 32768 || !hmac.Equal([]byte(sign(key, append([]byte(nonce+".reply."), b...))), []byte(r.Header.Get("X-ATV-Reply"))) {
		return nil, errors.New("Ответ службы не подтверждён.")
	}
	var out obj
	if json.Unmarshal(b, &out) != nil {
		return nil, errors.New("Некорректный ответ службы.")
	}
	if msg, ok := out["error"].(string); ok {
		return nil, errors.New(msg)
	}
	return out, nil
}

var phrases = map[string]string{"пауза": "pause", "поставь на паузу": "pause", "продолжи": "play", "домой": "home", "назад": "menu", "вверх": "up", "вниз": "down", "влево": "left", "вправо": "right", "выбери": "select", "громче": "volume_up", "тише": "volume_down", "включи": "wake", "выключи": "sleep", "приложения": "apps"}

const youtubeWord = `(?:юту[бп]е?|ютьюбе?|youtube)`

var youtubeInCommand = regexp.MustCompile(`(?:^| )(?:(?:в|на) )?` + youtubeWord + `(?: |$)`)
var latestOnYouTube = regexp.MustCompile(`^(?:открой|включи|покажи|запусти) (?:последнее видео|последний ролик|последний выпуск|новое видео|новый ролик) (?:с канала |на канале |канала |от )?(@?[\pL\pN_.-]+(?: [\pL\pN_.&’'-]+){0,11})$`)

var otherScreen = regexp.MustCompile(` (?:на|в) (?:телефоне|айфоне|планшете|компьютере|ноутбуке|колонке)$`)

func command(text string, defaults map[string]string) obj {
	s := strings.ToLower(strings.Trim(strings.TrimSpace(text), ".,!?"))
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, ",", " ")), " ")
	s = strings.TrimPrefix(s, "джарвис ")
	s = strings.TrimSuffix(strings.TrimPrefix(s, "пожалуйста "), " пожалуйста")
	matched := false
	for _, label := range []string{"на apple tv", "на эпл тв", "на эппл тв", "на эпл тиви", "на эппл тиви", "apple tv", "эппл тв", "эпл тв", "эпл тиви", "эппл тиви"} {
		parts := strings.Fields(s)
		normalized := " " + strings.Join(parts, " ") + " "
		if strings.Contains(normalized, " "+label+" ") {
			s = strings.Join(strings.Fields(strings.Replace(normalized, " "+label+" ", " ", 1)), " ")
			matched = true
			break
		}
	}
	if matched || youtubeInCommand.MatchString(s) {
		request := strings.TrimSpace(youtubeInCommand.ReplaceAllString(s, " "))
		if parts := latestOnYouTube.FindStringSubmatch(request); parts != nil && !otherScreen.MatchString(parts[1]) {
			return obj{"op": "remote", "action": "youtube_latest", "channel": parts[1]}
		}
	}

	listRequest := s
	for _, verb := range []string{"открой ", "покажи ", "назови ", "перечисли "} {
		if strings.HasPrefix(s, verb) {
			listRequest = strings.TrimPrefix(s, verb)
			break
		}
	}
	if listRequest == "список приложений приставки" || (matched && (listRequest == "список приложений" || listRequest == "приложения")) {
		return obj{"op": "remote", "action": "apps"}
	}
	if v, ok := phrases[s]; matched && ok {
		return obj{"op": "remote", "action": v}
	}
	for _, prefix := range []string{"открой ", "запусти ", "включи "} {
		if name, ok := strings.CutPrefix(s, prefix); ok && name != "" {
			name = strings.TrimPrefix(name, "приложение ")
			if !matched && prefix != "открой " {
				return nil
			}
			if target, ok := defaultApp(defaults, name); ok {
				return obj{"op": "remote", "action": "launch", "app": target}
			}
			if !matched {
				return nil
			}
			if name == "ютуб" || name == "ютьюб" {
				name = "youtube"
			}
			return obj{"op": "remote", "action": "launch", "app": name}
		}
	}
	return nil
}
func (p *plugin) run(ctx context.Context, a obj) string {
	p.mu.RLock()
	host := strings.TrimSpace(p.ip)
	if a["action"] == "youtube_latest" {
		a["youtube_confirm"] = p.youtubeConfirm
	}
	p.mu.RUnlock()
	out, e := invoke(ctx, host, a)
	if e != nil {
		return e.Error()
	}
	msg, _ := out["message"].(string)
	return msg
}
func toolsList() []obj {
	return []obj{{"type": "function", "name": "apple_tv_remote", "description": "Управляет Apple TV. Если просят открыть последнее видео канала в YouTube, используй youtube_latest с channel, даже без слов Apple TV. В остальных случаях пользователь должен указать Apple TV. Для списка приложений приставки используй apps. Для запуска укажи в app название с номером варианта, если пользователь его назвал.", "parameters": obj{"type": "object", "properties": obj{"action": obj{"type": "string", "enum": []string{"pause", "play", "play_pause", "home", "menu", "up", "down", "left", "right", "select", "previous", "next", "wake", "sleep", "volume_up", "volume_down", "apps", "launch", "youtube_latest"}}, "channel": obj{"type": "string", "description": "Название канала или имя автора со слов пользователя, можно также @ник. Сначала выполни поиск по переданному имени."}, "app": obj{"type": "string"}}, "required": []string{"action"}}}}
}
func (p *plugin) handle(method string, raw json.RawMessage) any {
	var a obj
	switch method {
	case "init":
		var cfg struct {
			Settings    obj
			CommandTool bool `json:"command_tool"`
		}
		json.Unmarshal(raw, &cfg)
		p.commandTool = cfg.CommandTool
		p.configure(cfg.Settings)
		return obj{"api": 1, "tools": toolsList()}
	case "configure":
		json.Unmarshal(raw, &a)
		p.configure(a)
	case "voice.command":
		var r struct{ Text string }
		if json.Unmarshal(raw, &r) != nil {
			return obj{"status": "declined"}
		}
		p.mu.RLock()
		cmd := command(r.Text, p.defaults)
		p.mu.RUnlock()
		if cmd == nil {
			return obj{"status": "declined"}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 13*time.Second)
		defer cancel()
		p.mu.RLock()
		cmd["youtube_confirm"] = p.youtubeConfirm
		p.mu.RUnlock()
		out, err := invoke(ctx, p.host(), cmd)
		if err != nil {
			return obj{"status": "failed", "answer": err.Error()}
		}
		return obj{"status": "handled", "answer": out["message"]}
	case "panel.action":
		var r struct{ Action, Step, Value string }
		json.Unmarshal(raw, &r)
		if strings.HasPrefix(r.Action, "alias") {
			return p.aliasAction(r.Action, r.Step, r.Value, invoke)
		}
		return p.connection.handle(raw, p.host(), invoke)
	case "command":
		var s string
		json.Unmarshal(raw, &s)
		p.mu.RLock()
		cmd := command(s, p.defaults)
		p.mu.RUnlock()
		if cmd != nil {
			// The core gives command recognition two seconds. A cold Companion
			// connection may need discovery first. Let an accepted launch finish.
			if cmd["action"] == "youtube_latest" {
				if !p.commandTool {
					return nil
				} // Older panels can still call the declared voice tool.
				return obj{"tool": "apple_tv_remote", "arguments": obj{"action": "youtube_latest", "channel": cmd["channel"]}}
			}
			if cmd["action"] == "launch" {
				result := make(chan string, 1)
				go func() { result <- p.run(context.Background(), cmd) }()
				select {
				case message := <-result:
					return message
				case <-time.After(1400 * time.Millisecond):
					return "Пробую открыть приложение на Apple TV."
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 1650*time.Millisecond)
			defer cancel()
			answer := p.run(ctx, cmd)
			if cmd["action"] == "apps" && ctx.Err() != nil {
				// A cold read may exceed the fast-command budget. Let the voice
				// engine call the read-only apps tool with its normal timeout.
				return nil
			}
			return answer
		}
	case "tool":
		var v struct {
			Name      string
			Arguments obj
		}
		json.Unmarshal(raw, &v)
		if v.Name == "apple_tv_remote" && v.Arguments != nil {
			v.Arguments["op"] = "remote"
			return p.run(context.Background(), v.Arguments)
		}
	}
	return nil
}
func main() {
	p := new(plugin)
	for {
		var size uint32
		if binary.Read(os.Stdin, binary.LittleEndian, &size) != nil || size > 1<<20 {
			return
		}
		b := make([]byte, size)
		if _, e := io.ReadFull(os.Stdin, b); e != nil {
			return
		}
		var f struct {
			Method string
			Params json.RawMessage
		}
		if json.Unmarshal(b, &f) != nil || f.Method == "shutdown" {
			return
		}
		result, _ := json.Marshal(obj{"result": p.handle(f.Method, f.Params)})
		if binary.Write(os.Stdout, binary.LittleEndian, uint32(len(result))) != nil {
			return
		}
		if _, e := os.Stdout.Write(result); e != nil {
			return
		}
	}
}
