package app

import (
	"context"
	"fmt"

	"netease-music-mygo/internal/automix"
	"netease-music-mygo/internal/player"
	"netease-music-mygo/internal/speech"
)

// The models of smart transitions' full tier (#394): downloaded on the
// listener's word into the models' directory, beside the captions', whose
// ONNX Runtime they share; run in a helper process (internal/automix)
// while smart transitions are on.

// These find, download and run the models; tests replace them.
var (
	automixAvailable = automix.Available
	automixInstalled = automix.Installed
	downloadAutomix  = automix.Download
	removeAutomix    = automix.Remove
	newBeatFinder    = func(dir string) (beatFinder, error) { return automix.NewLocal(dir) }
)

// A beatFinder hears beats (automix.Analyzer).
type beatFinder interface {
	Beats(ctx context.Context, mono []float32) (automix.Grid, error)
	Close()
}

// automixState is the models': whether they are installed or downloading,
// and the helper that runs them, while it may.
type automixState struct {
	model  modelState
	finder beatFinder
}

// automixReady reports whether the models are installed, looking once.
func (a *app) automixReady() bool {
	m := &a.automix.model
	if !m.checked {
		m.checked = true
		if dir, err := modelDir(); err == nil {
			m.installed = automixAvailable() && automixInstalled(dir)
		}
	}
	return m.installed
}

// smartLevel is how far smart transitions go, as 歌曲过渡 shows it: by
// what the models hear, or by the songs' sound alone, their beats, keys and
// tone as the app measures them.
func (a *app) smartLevel() string {
	if a.automixReady() {
		return "完全体"
	}
	return "兼容"
}

// useAutomix gives the player the models while smart transitions are on
// and they are installed, and lets the helper go otherwise.
func (a *app) useAutomix() {
	if a.pl == nil {
		return
	}
	on := a.smartTransition() && a.automixReady()
	st := &a.automix
	if on && st.finder == nil {
		dir, err := modelDir()
		if err != nil {
			return
		}
		f, err := newBeatFinder(dir)
		if err != nil {
			// Not the runtime downloaded, or no executable to run: the
			// tier without, as if not installed.
			st.model.installed = false
			return
		}
		st.finder = f
	}
	if !on && st.finder != nil {
		st.finder.Close()
		st.finder = nil
	}
	if st.finder != nil {
		a.pl.Beats = player.BeatFinder(st.finder.Beats)
	} else {
		a.pl.Beats = nil
	}
}

// startAutomixDownload downloads the models, its progress shown as it goes.
func (a *app) startAutomixDownload() {
	m := &a.automix.model
	if m.downloading || m.installed || !automixAvailable() {
		return
	}
	dir, err := modelDir()
	if err != nil {
		m.err = "无法保存模型"
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.downloading, m.err, m.cancel = true, "", cancel
	m.done, m.total = 0, automix.Size(dir)
	go func() {
		var shown int64
		err := downloadAutomix(ctx, dir, func(done, total int64) {
			if done-shown < 1<<20 && done < total {
				return
			}
			shown = done
			a.post(func() {
				m.done, m.total = done, total
				if a.settingsView.open {
					a.redraw()
				}
			})
		})
		a.post(func() {
			if a.settingsView.open {
				a.redraw()
			}
			m.downloading, m.cancel = false, nil
			switch {
			case err == nil:
				m.installed, m.checked = true, true
				a.useAutomix()
			case ctx.Err() != nil:
			default:
				m.err = "下载失败，请检查网络后重试"
			}
		})
	}()
}

// cancelAutomixDownload stops the download, keeping what came in for the
// next.
func (a *app) cancelAutomixDownload() {
	if m := &a.automix.model; m.cancel != nil {
		m.cancel()
	}
}

// deleteAutomix lets the helper go and removes the models, and the
// runtime too unless captions use it.
func (a *app) deleteAutomix() {
	m := &a.automix.model
	if !m.installed {
		return
	}
	m.installed = false
	a.useAutomix()
	dir, err := modelDir()
	if err != nil {
		return
	}
	captions := a.modelReady()
	go func() {
		removeAutomix(dir)
		if !captions {
			removeRuntime(dir)
		}
	}()
}

// removeRuntime removes the ONNX Runtime the captions and the models share.
var removeRuntime = speech.RemoveRuntime

// automixRow is the models' row, under 歌曲过渡 while it is 智能: where
// their download stands is its value.
func (a *app) automixRow(k *settingsKit, on bool) {
	if !on && !k.searching {
		return
	}
	m := &a.automix.model
	var desc string
	switch {
	case !automixAvailable():
		desc = "设备不支持"
	case m.downloading:
		desc = fmt.Sprintf("正在下载 %s / %s", megabytes(m.done), megabytes(m.total))
	case a.automixReady():
		desc = "已下载，占用 " + megabytes(automix.DiskSize())
	case m.err != "":
		desc = m.err
	default:
		size := automix.DiskSize()
		if dir, err := modelDir(); err == nil {
			size = automix.Size(dir)
		}
		desc = "未下载，约 " + megabytes(size)
	}
	k.rowOf(settingRow{label: "完全体模型", desc: desc, keep: true, sub: true,
		tip: "Beat This! 拍点模型：听出每一拍和每个小节从哪开始，让两首歌按小节对齐交接"}, func() {
		switch {
		case !automixAvailable():
		case m.downloading:
			if k.button("automix-model", "取消", nil, false, false).Clicked() {
				a.cancelAutomixDownload()
			}
		case a.automixReady():
			k.confirm("automix-model", "删除", false, a.deleteAutomix)
		default:
			if k.button("automix-model", "下载", nil, false, false).Clicked() {
				a.startAutomixDownload()
			}
		}
	})
}
