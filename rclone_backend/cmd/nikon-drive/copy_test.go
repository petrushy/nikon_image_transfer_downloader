package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func files(t *testing.T, folder string) string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(folder, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			found = append(found, filepath.Base(p))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(found, " ")
}

func testCopier(t *testing.T) (*copier, string) {
	src := t.TempDir()
	write(t, src+"/2026/12/22/a.NEF", "raw")
	write(t, src+"/2026/12/22/b.JPG", "jpeg")
	write(t, src+"/2026/12/23/c.MOV", "video")
	return &copier{source: src, out: io.Discard}, src
}

func TestCopyNew(t *testing.T) {
	for types, want := range map[string]string{"all": "a.NEF b.JPG c.MOV", "raw": "a.NEF", "jpeg": "b.JPG"} {
		c, _ := testCopier(t)
		dst := t.TempDir()
		got := c.copyNew(context.Background(), settings{Folder: dst, Types: types})
		if n := int64(len(strings.Fields(want))); got.State != "idle" || got.Done != n {
			t.Errorf("%s: status = %+v, want %d done", types, got, n)
		}
		if f := files(t, dst); f != want {
			t.Errorf("%s: copied %q, want %q", types, f, want)
		}
	}
}

func TestExistingFilesAreNotReplaced(t *testing.T) {
	c, src := testCopier(t)
	dst := t.TempDir()
	s := settings{Folder: dst, Types: "all"}
	write(t, dst+"/2026/12/22/a.NEF", "edited by the user")
	write(t, dst+"/mine.txt", "other file")
	if got := c.copyNew(context.Background(), s); got.State != "idle" || got.Done != 2 {
		t.Errorf("first: %+v", got)
	}
	write(t, src+"/2026/12/24/d.NEF", "new")
	if got := c.copyNew(context.Background(), s); got.State != "idle" || got.Done != 1 {
		t.Errorf("second: %+v", got)
	}
	if text, _ := os.ReadFile(dst + "/2026/12/22/a.NEF"); string(text) != "edited by the user" {
		t.Errorf("edited file was replaced by %q", text)
	}
	if f := files(t, dst); f != "a.NEF b.JPG c.MOV d.NEF mine.txt" {
		t.Errorf("files: %q", f)
	}
}

func TestFolderProblems(t *testing.T) {
	c, _ := testCopier(t)
	missing := filepath.Join(t.TempDir(), "missing")
	got := c.copyNew(context.Background(), settings{Folder: missing, Types: "all"})
	if got.State != "error" || !strings.Contains(got.Message, "not found") {
		t.Errorf("missing folder: %+v", got)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("missing folder was created")
	}
	locked := t.TempDir()
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	got = c.copyNew(context.Background(), settings{Folder: locked, Types: "all"})
	if got.State != "error" || !strings.Contains(got.Message, "Not allowed") {
		t.Errorf("locked folder: %+v", got)
	}
}

func TestCopyOnce(t *testing.T) {
	c, _ := testCopier(t)
	dst := t.TempDir()
	c.start(settings{Folder: dst, Types: "all"})
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		t.Fatal("still running after one check")
	}
	if f := files(t, dst); f != "a.NEF b.JPG c.MOV" {
		t.Errorf("files: %q", f)
	}
}

func TestControl(t *testing.T) {
	c, _ := testCopier(t)
	var out bytes.Buffer
	c.out = &out
	first, second := t.TempDir(), t.TempDir()
	r, w := io.Pipe()
	ended := make(chan struct{})
	go func() { c.control(r); close(ended) }()

	waitFor := func(folder string) {
		t.Helper()
		for range 100 {
			if files(t, folder) == "a.NEF b.JPG c.MOV" {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("nothing copied to %s", folder)
	}
	_, _ = io.WriteString(w, `{"folder":"`+first+`","types":"all","interval":300}`+"\n")
	waitFor(first)
	_, _ = io.WriteString(w, "not json\n"+`{"folder":"`+second+`","types":"all","interval":300}`+"\n")
	waitFor(second)
	_ = w.Close()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("did not stop when the input ended")
	}
	if !strings.Contains(out.String(), `{"state":"idle","done":3,"total":0}`) {
		t.Errorf("output: %s", out.String())
	}
}
