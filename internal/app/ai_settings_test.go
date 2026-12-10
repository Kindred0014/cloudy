package app

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"netease-music-mygo/internal/ai"
)

// aiTestApp is a test app whose AI keys stay in memory, with the fake
// vendor an isolated profile has.
func aiTestApp(t *testing.T) *app {
	t.Helper()
	old := aiSecrets
	t.Cleanup(func() { aiSecrets = old })
	a := newTestApp()
	a.settings = defaultSettings()
	a.startFakeAI()
	return a
}

// The AI page offers no key until a vendor is chosen; with one and its key,
// kept in the keychain and shown only in part, the AI is ready, and a test
// of the connection says how it went (#416).
func TestAISettingsKeepTheKey(t *testing.T) {
	a := aiTestApp(t)
	a.openSettingsAt(settingsAI)
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	if !tt.HasText("服务商") || tt.HasText("API Key") {
		t.Fatal("a key is asked for before a vendor is chosen")
	}
	if a.aiReady() || a.aiClient() != nil {
		t.Fatal("the AI is ready with no vendor")
	}

	a.settings.AIVendor = "deepseek"
	tt.Frame()
	if !tt.HasText("填写…") || !tt.HasText("deepseek-flash") {
		t.Fatal("the vendor's key and first model aren't shown")
	}
	a.setAIKey("  sk-0123456789abcdef  ")
	tt.Frame()
	if got, _ := aiSecrets.Get("ai-key-deepseek"); string(got) != "sk-0123456789abcdef" {
		t.Fatalf("the keychain kept %q", got)
	}
	if !tt.HasText("sk-…cdef") || tt.HasText("sk-0123456789abcdef") {
		t.Error("the key isn't shown in part only")
	}
	if !a.aiReady() {
		t.Error("the AI isn't ready with a key")
	}

	a.aiTested(&ai.Error{Kind: ai.InvalidKey, StatusCode: 401}, 0)
	tt.Frame()
	if !tt.HasText("API Key 无效或权限不足，去设置 → AI 里检查一下") {
		t.Error("a bad key isn't said")
	}
	a.aiTested(nil, 1200*time.Millisecond)
	tt.Frame()
	if !tt.HasText("连接正常 · 1.2 秒") {
		t.Error("a good connection isn't said")
	}

	a.setAIKey("")
	if got, _ := aiSecrets.Get("ai-key-deepseek"); len(got) != 0 || a.aiReady() {
		t.Error("the key wasn't forgotten")
	}
}

// The isolated profile's vendor answers by itself, with any key.
func TestFakeAIAnswers(t *testing.T) {
	a := aiTestApp(t)
	a.settings.AIVendor = "fake"
	a.setAIKey("anything")
	resp, err := a.aiClient().Stream(context.Background(), ai.Request{Messages: []ai.Message{{Role: ai.User, Text: "回复两个字：可以"}}}, nil)
	if err != nil || resp.Text != "可以" {
		t.Fatalf("answered %q, %v", resp.Text, err)
	}
}
