package automix

import (
	"context"
	"os"
	"path/filepath"

	"netease-music-mygo/internal/speech"
)

// The models download from a release of the app, gzipped, as the
// captions' libraries do, through the same mirrors; each file is checked
// against its digest. Beat This! is its authors' final0 checkpoint
// (CPJKU/beat_this, MIT) as mosynthkey/beat_this_cpp exports it to ONNX
// (onnx/beat_this.onnx at 07ab790a), the export Folia checked against the
// model's Python. Another export of the same checkpoint,
// ashudesai/songbird-models' final0.onnx, hears only the first 300 frames
// of a chunk: its graph was traced on 300.
const modelsBase = "https://github.com/nya-owo/cloudy/releases/download/automix-models-1/"

// ModelsName is the models' directory under the models' root.
const ModelsName = "automix-1"

var beatFile = speech.GzipFile{
	Name: "beat-this-final0.onnx", URL: modelsBase + "beat-this-final0.onnx.gz",
	Size: 83077778, SHA256: "c5c1466e08abdb03fdeb50668a06f244b787d564c212490482231a9cfbe9ccbd",
	GzSize: 75250817, GzSHA256: "59c0b39e088b8cca83013009a06785c8a337ef7c44d608ac5a1122235e842a2b",
}

// modelFiles are the models the full tier needs; tests replace them.
var modelFiles = []speech.GzipFile{beatFile}

// Available reports whether the models can run on this platform.
func Available() bool { return speech.RuntimeAvailable() }

// Size is how many bytes Download downloads at most: the models, and the
// runtime unless captions brought it.
func Size(root string) int64 {
	var n int64
	for _, f := range modelFiles {
		n += f.GzSize
	}
	if !speech.RuntimeInstalled(root) {
		n += speech.RuntimeSize()
	}
	return n
}

// DiskSize is how many bytes the models take, installed.
func DiskSize() int64 {
	var n int64
	for _, f := range modelFiles {
		n += f.Size
	}
	return n
}

// Installed reports whether the models and the runtime are in root, whole.
func Installed(root string) bool {
	if !speech.RuntimeInstalled(root) {
		return false
	}
	for _, f := range modelFiles {
		info, err := os.Stat(filepath.Join(root, ModelsName, f.Name))
		if err != nil || info.Size() != f.Size {
			return false
		}
	}
	return true
}

// Download downloads the runtime and the models into root, telling
// progress how many bytes are in, until ctx ends. What came in before goes
// on from where it stopped.
func Download(ctx context.Context, root string, progress func(done, total int64)) error {
	total := Size(root)
	var before int64
	if !speech.RuntimeInstalled(root) {
		if err := speech.DownloadRuntime(ctx, root, progress); err != nil {
			return err
		}
		before = speech.RuntimeSize()
	}
	dir := filepath.Join(root, ModelsName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, f := range modelFiles {
		if err := speech.FetchGzip(ctx, dir, f, func(n int64) { progress(before+n, total) }); err != nil {
			return err
		}
		before += f.GzSize
		progress(before, total)
	}
	return nil
}

// Remove removes the models from root; the runtime stays, for captions.
func Remove(root string) error { return os.RemoveAll(filepath.Join(root, ModelsName)) }

// NewLocal is an Analyzer of the models in root, run by this executable,
// once the runtime is checked to be the one downloaded.
func NewLocal(root string) (*Analyzer, error) {
	lib, err := speech.Runtime(root)
	if err != nil {
		return nil, err
	}
	exe, err := Executable()
	if err != nil {
		return nil, err
	}
	return NewAnalyzer(exe, lib, filepath.Join(root, ModelsName)), nil
}
