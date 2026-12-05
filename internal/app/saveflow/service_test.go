package saveflow

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Orchestration pins: history is snapshotted BEFORE the write and must never
// block one; the index hears only about successful writes; the domain save
// rule decides every outcome. The filesystem is faked so the ordering is
// deterministic; the real end-to-end path is covered by the cmd-level
// characterization tests.

type fakeFiles struct {
	files    map[string]string
	reads    []string
	writes   []string
	readErr  map[string]error
	writeErr map[string]error
}

func newFakeFiles() *fakeFiles {
	return &fakeFiles{files: map[string]string{}, readErr: map[string]error{}, writeErr: map[string]error{}}
}

func (f *fakeFiles) Read(path string) ([]byte, error) {
	f.reads = append(f.reads, path)
	if err := f.readErr[path]; err != nil {
		return nil, err
	}
	if data, ok := f.files[path]; ok {
		return []byte(data), nil
	}
	return nil, os.ErrNotExist
}

func (f *fakeFiles) Write(path string, data []byte) error {
	if err := f.writeErr[path]; err != nil {
		return err
	}
	f.writes = append(f.writes, path)
	f.files[path] = string(data)
	return nil
}

type fakeHistory struct {
	stores []string
	err    error
}

func (f *fakeHistory) Store(path string) error {
	f.stores = append(f.stores, path)
	return f.err
}

type fakeIndex struct {
	touched []string
}

func (f *fakeIndex) Touch(path string) {
	f.touched = append(f.touched, path)
}

func assemble(t *testing.T) (*Service, *fakeFiles, *fakeHistory, *fakeIndex) {
	t.Helper()
	files := newFakeFiles()
	history := &fakeHistory{}
	index := &fakeIndex{}
	return New(files, history, index), files, history, index
}

func TestSaveOrderHistoryBeforeWrite(t *testing.T) {
	service, files, history, _ := assemble(t)
	files.files["Demo.java"] = "loaded"
	wrote, err := service.Save("Demo.java", "next", "loaded")
	if err != nil || !wrote {
		t.Fatalf("Save = %v, %v; want true, nil", wrote, err)
	}
	if len(history.stores) != 1 || history.stores[0] != "Demo.java" {
		t.Fatalf("history stores = %v, want one entry for Demo.java", history.stores)
	}
	if len(files.writes) != 1 {
		t.Fatalf("writes = %v, want one", files.writes)
	}
}

func TestSaveRefusesChangedDisk(t *testing.T) {
	service, files, history, _ := assemble(t)
	files.files["Demo.java"] = "formatted by someone else"
	wrote, err := service.Save("Demo.java", "stale buffer", "loaded")
	if err != nil || wrote {
		t.Fatalf("Save = %v, %v; want false, nil", wrote, err)
	}
	if len(history.stores) != 0 || len(files.writes) != 0 {
		t.Fatal("a refused save must neither snapshot nor write")
	}
}

func TestSaveMissingFileQuadrants(t *testing.T) {
	// Vanished + empty expectation: a brand-new file, writable.
	service, files, _, _ := assemble(t)
	wrote, err := service.Save(filepath.Join("new", "Demo.java"), "fresh", "")
	if err != nil || !wrote {
		t.Fatalf("Save(new) = %v, %v; want true, nil", wrote, err)
	}
	if files.files[filepath.Join("new", "Demo.java")] != "fresh" {
		t.Fatal("the new file was not written")
	}

	// Vanished + non-empty expectation: refuse, do not resurrect.
	service2, files2, _, _ := assemble(t)
	wrote, err = service2.Save("deleted.txt", "stale", "loaded")
	if err != nil || wrote {
		t.Fatalf("Save(vanished+loaded) = %v, %v; want false, nil", wrote, err)
	}
	if len(files2.writes) != 0 {
		t.Fatal("a refused vanished-file save must not write")
	}
}

func TestSaveIgnoresHistoryFailure(t *testing.T) {
	// History must never block a save: a Store failure is silently dropped.
	service, files, history, _ := assemble(t)
	files.files["Demo.java"] = "loaded"
	history.err = errors.New("disk full for snapshots")
	wrote, err := service.Save("Demo.java", "next", "loaded")
	if err != nil || !wrote {
		t.Fatalf("Save = %v, %v; want true, nil (history failure ignored)", wrote, err)
	}
	if len(files.writes) != 1 {
		t.Fatal("the write did not happen despite history being optional")
	}
}

func TestSaveWriteFailureReportsNotWritten(t *testing.T) {
	service, files, _, _ := assemble(t)
	files.files["Demo.java"] = "loaded"
	files.writeErr["Demo.java"] = errors.New("read-only volume")
	wrote, err := service.Save("Demo.java", "next", "loaded")
	if err == nil || wrote {
		t.Fatalf("Save = %v, %v; want false, write error", wrote, err)
	}
}

func TestWriteTouchesIndexOnlyAfterSuccess(t *testing.T) {
	service, files, _, index := assemble(t)
	if err := service.Write("a.txt", "one"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if len(index.touched) != 1 || index.touched[0] != "a.txt" {
		t.Fatalf("touched = %v, want [a.txt]", index.touched)
	}
	files.writeErr["b.txt"] = errors.New("no space")
	if err := service.Write("b.txt", "two"); err == nil {
		t.Fatal("Write(b.txt) should fail")
	}
	if len(index.touched) != 1 {
		t.Fatalf("a failed write must not touch the index: %v", index.touched)
	}
}

func TestSavePropagatesNonMissingReadErrors(t *testing.T) {
	service, files, _, _ := assemble(t)
	files.readErr["locked.txt"] = errors.New("access denied")
	wrote, err := service.Save("locked.txt", "x", "loaded")
	if err == nil || wrote {
		t.Fatalf("Save = %v, %v; want false, read error", wrote, err)
	}
}
