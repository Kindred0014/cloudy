package app

import (
	"netease-music-mygo/internal/ai"
)

// startFakeAI gives an isolated profile a vendor that answers by itself,
// with no key of anyone's, kept in memory: for the AI features to be tried
// and checked through the MCP.
func (a *app) startFakeAI() {
	aiSecrets = &memorySecrets{}
	srv := ai.NewFakeServerFunc(fakeAIReply)
	a.ai.fake = ai.Vendor{ID: "fake", Name: "测试服务商（仅隔离实例）", Protocol: ai.OpenAI, BaseURL: srv.URL + "/v1", Models: []string{"fake-model"}}
}

// fakeAIReply is what the fake vendor says to a request: what each feature
// asks for, made up, and to anything else, a word.
func fakeAIReply(r ai.Request) (ai.FakeReply, bool) {
	return ai.FakeReply{Text: []string{"可", "以"}}, true
}
