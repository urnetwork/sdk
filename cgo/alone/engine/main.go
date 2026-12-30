//go:build sidecar_alone

// engine <overlay.json> <out.json> <folder>: a model for the journeys' devices, which is small and answers at once. The one
// stand-in is Google's LiteRT-LM library (library/litert_lm.c, which this program only compiles). ur-engine and its
// confinement, the binding, the download and its checks are the released ones, so the programs only name other files, by
// their size and SHA-256, in the release's own lists:
//
//	infer_manifest.json           the library for the programs' computer, in an archive at Google's own address, and the smaller model
//	infer_manifest_released.json  the model, as one that a release has named
//	infer_manifest_index          the model's index, as each build carries it
//
// They come into the overlay out.json, which begins as overlay.json. The folder gets what the journeys' server gives out, by
// URNETWORK_ALONE_ENGINE: the archive, and in models the model as config holds one. It also gets the library by itself, which
// lies beside a phone's and the Mac's program as in their app's bundle.
//
// Run in sdk/cgo, with a C compiler, before every program of the journeys is built and before legs. The programs' computer is
// this one unless GOOS and GOARCH name another, as they do for go build and for legs; cc then has to compile for that one.
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/build"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"

	"github.com/urnetwork/sidecar"
)

const (
	// The model that the journeys take, by its name in the manifest.
	modelName = "gemma-4-e2b"
	// Where the answers begin in the model's file, and how much litert_lm.c reads of them.
	knowsAt, knowsSize = 64, 4096
	// More than one part of a download.
	modelByteCount = 17 * 1024 * 1024
)

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "engine <overlay.json> <out.json> <folder>")
		os.Exit(1)
	}
	if err := run(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(from string, to string, folder string) error {
	folder, err := filepath.Abs(folder)
	if err != nil {
		return err
	}
	core, err := filepath.EvalSymlinks("../../sidecar")
	if err != nil {
		return err
	}
	if core, err = filepath.Abs(core); err != nil {
		return err
	}
	settings := sidecar.DefaultInferSettings()
	manifest, err := sidecar.InferReleaseManifest(settings)
	if err != nil {
		return err
	}
	platform := build.Default.GOOS + "/" + build.Default.GOARCH
	engine, model := manifest.Engine(platform), manifest.Model(modelName)
	if engine == nil || len(engine.Libraries) != 1 || engine.Libraries[0].Deflated == nil || model == nil || len(model.Files) != 1 {
		return fmt.Errorf("the manifest's engine for %s or its %s changed: read it again", platform, modelName)
	}
	models := filepath.Join(folder, "models")
	if err := os.MkdirAll(models, 0o755); err != nil {
		return err
	}
	if err := makeLibrary(engine.Libraries[0], folder); err != nil {
		return err
	}
	index, err := makeModel(model.Files[0], models, settings)
	if err != nil {
		return err
	}
	// the manifest's own reader checks what stands in it now
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if _, err := sidecar.ParseInferManifest(encoded, settings); err != nil {
		return err
	}
	released, err := releasedWith(filepath.Join(core, "infer_manifest_released.json"), index, model.Files[0].Name)
	if err != nil {
		return err
	}
	overlay := struct{ Replace map[string]string }{}
	content, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(content, &overlay); err != nil {
		return err
	}
	if overlay.Replace == nil {
		overlay.Replace = map[string]string{}
	}
	for name, content := range map[string][]byte{
		"infer_manifest.json": encoded, "infer_manifest_released.json": released, "infer_manifest_index/" + index.FileSha256() + ".json": index.Bytes(),
	} {
		made := filepath.Join(folder, path.Base(name))
		if err := os.WriteFile(made, content, 0o644); err != nil {
			return err
		}
		overlay.Replace[filepath.Join(core, filepath.FromSlash(name))] = made
	}
	content, err = json.MarshalIndent(overlay, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(to, content, 0o644)
}

// The library, built here, by itself and in an archive of the publisher's name, and library's pins for it.
func makeLibrary(library *sidecar.InferManifestFile, folder string) error {
	built := filepath.Join(folder, library.Name)
	if said, err := exec.Command("cc", "-shared", "-fPIC", "-fvisibility=hidden", "-O2", "-Wall", "-Werror", "-pthread", "-o", built, "alone/engine/library/litert_lm.c").CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, said)
	}
	content, err := os.ReadFile(built)
	if err != nil {
		return err
	}
	archive := &bytes.Buffer{}
	writer := zip.NewWriter(archive)
	entry, err := writer.Create("lib/linux_x86_64/" + library.Name)
	if err != nil {
		return err
	}
	if _, err := entry.Write(content); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	reader, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil {
		return err
	}
	offset, err := reader.File[0].DataOffset()
	if err != nil {
		return err
	}
	digest := sha256.Sum256(content)
	library.ByteCount, library.Sha256 = int64(len(content)), hex.EncodeToString(digest[:])
	library.Deflated.Offset, library.Deflated.ByteCount, library.Deflated.ArchiveByteCount = offset, int64(reader.File[0].CompressedSize64), int64(archive.Len())
	return os.WriteFile(filepath.Join(folder, path.Base(library.Url)), archive.Bytes(), 0o644)
}

// The model's file with the journeys' answers in it, its index and config's list of it, and file's pins for it.
func makeModel(file *sidecar.InferManifestModelFile, folder string, settings *sidecar.InferSettings) (*sidecar.InferModelIndex, error) {
	answers, err := os.ReadFile("alone/engine/answers.txt")
	if err != nil {
		return nil, err
	}
	if knowsSize <= len(answers) {
		return nil, fmt.Errorf("the answers have %d bytes, and the library reads %d", len(answers), knowsSize)
	}
	content := make([]byte, modelByteCount)
	copy(content, "LITERTLM")
	copy(content[knowsAt:], answers)
	for i := knowsAt + knowsSize; i < len(content); i++ {
		content[i] = byte(i * 31 >> 3)
	}
	index, err := sidecar.InferModelIndexBuild(bytes.NewReader(content), settings.ModelChunkByteCount, settings)
	if err != nil {
		return nil, err
	}
	file.ByteCount, file.Sha256, file.IndexSha256 = index.ByteCount(), index.FileSha256(), index.IndexSha256()
	list, err := json.Marshal(map[string]any{"files": []any{releasedRow(index, file.Name)}})
	if err != nil {
		return nil, err
	}
	for name, content := range map[string][]byte{file.Name: content, file.Name + ".index.json": index.Bytes(), "manifest.json": list} {
		if err := os.WriteFile(filepath.Join(folder, name), content, 0o644); err != nil {
			return nil, err
		}
	}
	return index, nil
}

// A model's file as config lists it.
func releasedRow(index *sidecar.InferModelIndex, name string) map[string]any {
	return map[string]any{"name": name, "bytes": index.ByteCount(), "sha256": index.FileSha256(), "index_sha256": index.IndexSha256()}
}

// The released models' list with this one added, in the list's own form.
func releasedWith(file string, index *sidecar.InferModelIndex, name string) ([]byte, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	rows := []json.RawMessage{}
	if err := json.Unmarshal(content, &rows); err != nil {
		return nil, err
	}
	row, err := sidecar.CanonicalJson(fmt.Appendf(nil, `{"byte_count":%d,"index_sha256":%q,"name":%q,"sha256":%q}`, index.ByteCount(), index.IndexSha256(), name, index.FileSha256()))
	if err != nil {
		return nil, err
	}
	made := &bytes.Buffer{}
	io.WriteString(made, "[\n")
	for _, row := range append(rows, row) {
		if made.Len() > 2 {
			io.WriteString(made, ",\n")
		}
		made.WriteString("  ")
		made.Write(row)
	}
	io.WriteString(made, "\n]\n")
	return made.Bytes(), nil
}
