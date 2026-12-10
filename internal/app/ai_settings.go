package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"netease-music-mygo/internal/ai"
	"netease-music-mygo/internal/lyrics"
)

// The AI features talk to a vendor the listener chose, with their own key
// (#416): Cloudy is no party to it. Without a key, none of them shows.

// aiSecrets is the keychain the keys are kept in, never a file; tests and an
// isolated profile swap it for one in memory.
var aiSecrets secretStore = mygo.Secrets

type secretStore interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

// memorySecrets keeps keys for as long as Cloudy runs.
type memorySecrets struct {
	mu   sync.Mutex
	keys map[string][]byte
}

func (m *memorySecrets) Get(key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.keys[key], nil
}

func (m *memorySecrets) Set(key string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.keys == nil {
		m.keys = map[string][]byte{}
	}
	m.keys[key] = value
	return nil
}

func (m *memorySecrets) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keys, key)
	return nil
}

func aiKeyName(vendor string) string { return "ai-key-" + vendor }

// aiState is what the AI settings hold between frames.
type aiState struct {
	keys map[string]string // read from the keychain, by vendor
	// unkept are the vendors whose key the keychain would not take: held
	// only while Cloudy runs.
	unkept map[string]bool
	fake   ai.Vendor // the isolated profile's vendor that answers itself

	testing bool
	tested  string // how the last test of the connection went
	testBad bool

	dialog aiDialog
	list   aiList // the AI's song list, its panel
	pasted struct{ q, text string }
	roam   aiRoam // AI 漫游 under way

	job     aiLyricsJob         // the AI's translation of a song's lyrics
	kept    map[string]aiLyrics // the translations kept, by aiLyricsKey
	filled  *lyrics.Line        // the lyrics last looked at for one kept
	filledN int
}

// aiDialog asks for a key, or for a model's name.
type aiDialog struct {
	open  bool
	model bool // a model's name, rather than a key
	text  string
}

// aiVendors are the vendors to choose among: in an isolated profile, one
// more that answers itself, for Cloudy to be tried without a key.
func (a *app) aiVendors() []ai.Vendor {
	vs := ai.Vendors()
	if a.ai.fake.ID != "" {
		vs = append(vs, a.ai.fake)
	}
	return vs
}

// aiVendor is the vendor chosen, if any.
func (a *app) aiVendor() (ai.Vendor, bool) {
	for _, v := range a.aiVendors() {
		if v.ID == a.settings.AIVendor {
			return v, true
		}
	}
	return ai.Vendor{}, false
}

// aiKey is the key for vendor, read from the keychain the first time.
func (a *app) aiKey(vendor string) string {
	if key, ok := a.ai.keys[vendor]; ok {
		return key
	}
	if a.ai.keys == nil {
		a.ai.keys = map[string]string{}
	}
	b, _ := aiSecrets.Get(aiKeyName(vendor))
	a.ai.keys[vendor] = string(b)
	return string(b)
}

// aiModel is the model chosen for the vendor: its first preset unless the
// listener picked another.
func (a *app) aiModel(v ai.Vendor) string {
	if a.settings.AIModel != "" {
		return a.settings.AIModel
	}
	if len(v.Models) > 0 {
		return v.Models[0]
	}
	return ""
}

// aiReady reports whether a vendor is chosen and has a key: whether the AI
// features show.
func (a *app) aiReady() bool {
	v, ok := a.aiVendor()
	return ok && a.aiKey(v.ID) != ""
}

// aiClient is a client of the vendor chosen, nil while none is ready.
func (a *app) aiClient() *ai.Client {
	v, ok := a.aiVendor()
	if !ok || a.aiKey(v.ID) == "" {
		return nil
	}
	return ai.NewClient(v, a.aiKey(v.ID), a.aiModel(v))
}

// aiVendorName is what the vendor chosen is called, for saying where what
// is sent goes.
func (a *app) aiVendorName() string {
	v, _ := a.aiVendor()
	name, _, _ := strings.Cut(v.Name, "（")
	return name
}

// setAIKey keeps key for the vendor chosen, or forgets it when empty.
func (a *app) setAIKey(key string) {
	v, ok := a.aiVendor()
	if !ok {
		return
	}
	key = strings.TrimSpace(key)
	if a.ai.keys == nil {
		a.ai.keys = map[string]string{}
	}
	if a.ai.unkept == nil {
		a.ai.unkept = map[string]bool{}
	}
	a.ai.keys[v.ID] = key
	a.ai.tested = ""
	var err error
	if key == "" {
		err = aiSecrets.Delete(aiKeyName(v.ID))
		a.ai.unkept[v.ID] = false
	} else {
		err = aiSecrets.Set(aiKeyName(v.ID), []byte(key))
		a.ai.unkept[v.ID] = err != nil
	}
	_ = err
	a.redraw()
}

// testAI asks the vendor chosen for a word, to see that the key and the
// model work.
func (a *app) testAI() {
	client := a.aiClient()
	if client == nil || a.ai.testing {
		return
	}
	a.ai.testing, a.ai.tested = true, ""
	start := time.Now()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := client.Stream(ctx, ai.Request{Messages: []ai.Message{{Role: ai.User, Text: "回复两个字：可以"}}}, nil)
		took := time.Since(start)
		a.post(func() { a.aiTested(err, took) })
	}()
}

// aiTested says how a test of the connection went.
func (a *app) aiTested(err error, took time.Duration) {
	a.ai.testing = false
	a.ai.testBad = err != nil
	if err != nil {
		a.ai.tested = aiErrorText(err)
		return
	}
	a.ai.tested = "连接正常"
	if took >= time.Second {
		a.ai.tested = fmt.Sprintf("连接正常 · %.1f 秒", took.Seconds())
	}
}

// aiErrorText says what went wrong with a request, in the listener's words.
func aiErrorText(err error) string {
	var e *ai.Error
	if errors.As(err, &e) {
		return strings.TrimSuffix(e.UserMessage(), "。")
	}
	return "请求失败"
}

// maskKey shows enough of a key to tell it, as sk-…3f9a.
func maskKey(key string) string {
	r := []rune(key)
	if len(r) <= 8 {
		return "已填写"
	}
	head, _, found := strings.Cut(key, "-")
	if !found || len(head) > 6 {
		head = ""
	} else {
		head += "-"
	}
	return head + "…" + string(r[len(r)-4:])
}

var iconAI = strokeIcon(`<path d="M4.5 5.5h15a1 1 0 0 1 1 1v9a1 1 0 0 1-1 1H10l-4.5 3.5v-3.5h-1a1 1 0 0 1-1-1v-9a1 1 0 0 1 1-1z"/><path d="M12 8.2l.9 1.9 1.9.9-1.9.9-.9 1.9-.9-1.9-1.9-.9 1.9-.9z"/>`)

// settingsAIPage is the vendor, the key and the model the AI features use.
func (a *app) settingsAIPage(k *settingsKit) {
	s := &a.settings
	k.group("连接", func() {
		vendors := a.aiVendors()
		labels := []string{"不使用"}
		chosen := labels[0]
		for _, v := range vendors {
			labels = append(labels, v.Name)
			if v.ID == s.AIVendor {
				chosen = v.Name
			}
		}
		k.row("服务商", "用你自己的 API Key 直接连接服务商，请求不经过 Cloudy。每个 AI 功能会写明发出去的是什么", func() {
			k.choose("ai-vendor", "服务商", chosen, labels, func(i int) {
				s.AIVendor, s.AIModel = "", ""
				if i > 0 {
					s.AIVendor = vendors[i-1].ID
				}
				a.ai.tested = ""
				a.changed()
			})
		})
		v, ok := a.aiVendor()
		if !ok {
			return
		}
		key := a.aiKey(v.ID)
		value, actions := maskKey(key), []string{"更改…", "清除"}
		row := settingRow{label: "API Key", desc: "只存在这台电脑的系统凭据里，不会写进文件或日志"}
		if a.ai.unkept[v.ID] {
			row = settingRow{label: "API Key", desc: "这台电脑存不了 Key，重启后要重新填", warn: true}
		}
		k.rowOf(row, func() {
			if key == "" {
				if b := k.button("ai-key", "填写…", nil, false, false); b.Clicked() {
					a.growFrom("ai-key", b, 14)
					a.ai.dialog = aiDialog{open: true}
				}
				return
			}
			k.menu("ai-key", "API Key", value, actions, func(i int) {
				if actions[i] == "清除" {
					a.setAIKey("")
					return
				}
				a.ai.dialog = aiDialog{open: true}
			})
		})
		models := append([]string(nil), v.Models...)
		model := a.aiModel(v)
		custom := model
		for _, m := range models {
			if m == model {
				custom = ""
			}
		}
		if custom != "" {
			models = append(models, custom)
		}
		models = append(models, "自定义…")
		k.row("模型", "预设的是这家常用的几个；服务商出了新模型，可以在「自定义…」里填它的名字", func() {
			k.choose("ai-model", "模型", model, models, func(i int) {
				if models[i] == "自定义…" {
					a.ai.dialog = aiDialog{open: true, model: true, text: custom}
					return
				}
				s.AIModel = models[i]
				if i == 0 {
					s.AIModel = ""
				}
				a.ai.tested = ""
				a.changed()
			})
		})
		state := a.ai.tested
		if a.ai.testing {
			state = "正在连接…"
		}
		k.rowOf(settingRow{label: "测试连接", desc: state, keep: true, warn: a.ai.testBad && state != "" && !a.ai.testing}, func() {
			if k.button("ai-test", "测试", nil, key == "" || a.ai.testing, false).Clicked() {
				a.testAI()
			}
		})
		k.row("参考我常听的歌手", "问 AI 要歌时，把你最近 90 天播放最多的 20 位歌手名一起发过去，挑的歌会更合你口味", func() {
			k.toggle("ai-top", "参考我常听的歌手", &a.settings.AITopArtists, false, a.changed)
		})
	})
}

// aiDialogView asks for the key of the vendor chosen, or a model's name.
func (a *app) aiDialogView(c *ui.Context) {
	d := &a.ai.dialog
	p := a.pal
	a.dialog(c, "ai-key", 0.35, &d.open, func(panel ui.Element) {
		a.dialogPane(panel, 26, false)
		ink := a.inkOn(false)
		panel.Width(420).TextColor(ink.text)
		title, sub, hint := "填写 API Key", a.aiVendorName()+"的 Key 只存在这台电脑的系统凭据里，直接发给"+a.aiVendorName()+"，不经过 Cloudy", "粘贴 API Key"
		if d.model {
			title, sub, hint = "自定义模型", "填服务商文档里的模型名称", "模型名称"
		}
		dialogHeader(c, ink, title, sub, func() { d.open = false })
		save := func() {
			text := strings.TrimSpace(d.text)
			if text == "" {
				return
			}
			d.open = false
			if d.model {
				a.settings.AIModel = text
				a.ai.tested = ""
				a.changed()
				return
			}
			a.setAIKey(text)
		}
		ui.Column(c).Padding(0, 28).Children(func() {
			in := ui.TextInput(c.Key("text"), &d.text).Placeholder(hint).Label(hint).FontSize(14).AutoFocus()
			if !d.model {
				in.Password()
			}
			if in.Submitted() {
				save()
			}
		})
		dialogFooter(c, func() {
			if settingButton(c.Key("cancel"), ink, "取消", nil, false, false).Clicked() {
				d.open = false
			}
			if primaryButton(c.Key("ok"), "保存", nil, p, strings.TrimSpace(d.text) == "").Clicked() {
				save()
			}
		})
	})
}
