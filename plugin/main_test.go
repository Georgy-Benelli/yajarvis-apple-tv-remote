package main

import "testing"

func TestCommandScope(t *testing.T) {
	for s, want := range map[string]string{"поставь apple tv на паузу": "pause", "эпл тв домой": "home", "пауза": "", "поставь музыку на паузу": "", "какая apple tv лучше": "", "открой youtube на компьютере": ""} {
		c := command(s, nil)
		if c == nil && want == "" {
			continue
		}
		if c == nil || c["action"] != want {
			t.Errorf("%s: %v", s, c)
		}
	}
}
func TestLocalIP(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "169.254.169.254", "example.com", "10.20.30.40:80", "8.8.8.8"} {
		if local(s) {
			t.Fatal(s)
		}
	}
}

func TestLaunchInstalledAppByVoice(t *testing.T) {
	for s, want := range map[string]string{"открой plex на apple tv": "plex", "apple tv запусти приложение infuse": "infuse", "включи ютуб на эпл тв": "youtube"} {
		got := command(s, nil)
		if got["action"] != "launch" || got["app"] != want {
			t.Errorf("%q: %v", s, got)
		}
	}
}

func TestSpokenListRequest(t *testing.T) {
	for _, s := range []string{"Открой список приложений приставки, пожалуйста.", "Покажи список приложений на Эппл ТВ"} {
		if c := command(s, nil); c["action"] != "apps" {
			t.Errorf("%s: %v", s, c)
		}
	}
	if c := command("открой список приложений на телефоне", nil); c != nil {
		t.Fatal(c)
	}
	if c := command("открой Элиза вариант 2 на Эппл ТВ", nil); c["app"] != "элиза вариант 2" {
		t.Fatal(c)
	}
}

func TestConfiguredDefaultApps(t *testing.T) {
	p := new(plugin)
	p.configure(obj{"default_apps": " YouTube \n Элиза = Eliza Hub — вариант 2 \n Инфьюз=Infuse"})
	for text, expected := range map[string]string{
		"открой ютуб": "YouTube", "Открой Элизу, пожалуйста.": "Eliza Hub — вариант 2",
		"открой приложение Elisa": "Eliza Hub — вариант 2", "открой инфьюз": "Infuse",
		"открой элизу на телефоне": "", "открой Plex": "", "включи ютуб": "", "ютуб": "",
		"открой Plex на Apple TV": "plex",
	} {
		got := command(text, p.defaults)
		if expected == "" && got == nil {
			continue
		}
		if got["app"] != expected {
			t.Errorf("%s: %#v", text, got)
		}
	}
	p.configure(obj{"default_apps": ""})
	if command("открой ютуб", p.defaults) != nil {
		t.Fatal("removed default still active")
	}
}

func TestUserNamesTakePriorityOverKnownPronunciations(t *testing.T) {
	p := new(plugin)
	p.configure(obj{"default_apps": []any{
		obj{"target": "tv.alpha", "label": "Rare Player", "alias": "Elisa"},
		obj{"target": "tv.beta", "label": "Another Player", "alias": "Eliza"},
		obj{"target": "tv.gamma", "label": "Other Radio", "alias": "радио на кухне"},
	}})
	for text, want := range map[string]string{"открой Elisa": "tv.alpha", "открой Eliza": "tv.beta", "открой Rare Player": "tv.alpha", "открой радио на кухне": "tv.gamma"} {
		if got := command(text, p.defaults); got["app"] != want {
			t.Fatal(text, got)
		}
	}
	if got := command("открой элизу", p.defaults); got != nil {
		t.Fatal("ambiguous pronunciation", got)
	}
}

func TestLatestYouTubeForAppleTV(t *testing.T) {
	for phrase, channel := range map[string]string{
		"Джарвис, включи последнее видео на ютубе Александра Шумского": "александра шумского",
		"Включи последний ролик Тройдера на YouTube":                   "тройдера",
		"Открой последнее видео на YouTube с канала The Slow Mo Guys":  "the slow mo guys",
	} {
		got := command(phrase, nil)
		if got["action"] != "youtube_latest" || got["channel"] != channel {
			t.Fatal(phrase, got)
		}
	}
	for _, phrase := range []string{"Открой последнее видео ютубе Вилсаком", "Открой в ютуб последнее видео Вилсаком.", "включи последний ролик Wylsacom на YouTube", "покажи на ютубе последнее видео с канала NASA", "открой на Apple TV последний выпуск вилсакома"} {
		got := command(phrase, nil)
		if got["action"] != "youtube_latest" || got["channel"] == "" {
			t.Fatal(phrase, got)
		}
	}
	for _, phrase := range []string{"открой последнее видео Вилсаком", "открой в ютуб последнее видео вилсаком на телефоне", "покажи на ютубе обзор вилсакома"} {
		if got := command(phrase, nil); got != nil {
			t.Fatal(phrase, got)
		}
	}
}

func TestFreshVideoDelegatesExecutionOnlyToCapableHosts(t *testing.T) {
	var p plugin
	input := []byte(`"Открой последнее видео ютубе Вилсаком"`)
	if got := p.handle("command", input); got != nil {
		t.Fatal(got)
	}
	p.handle("init", []byte(`{"command_tool":true}`))
	got := p.handle("command", input).(obj)
	args := got["arguments"].(obj)
	if got["tool"] != "apple_tv_remote" || args["action"] != "youtube_latest" || args["channel"] != "вилсаком" {
		t.Fatal(got)
	}
}
