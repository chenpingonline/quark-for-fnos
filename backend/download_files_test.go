package main

import (
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"testing"
)

func TestDownloadFilesRejectLinks(t *testing.T) {
	for _, kind := range []string{"cache-directory", "partial-symlink", "partial-hardlink", "target-directory", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			root, out := t.TempDir(), t.TempDir()
			victim := filepath.Join(out, "victim")
			if err := os.WriteFile(victim, []byte("untouched"), 0600); err != nil {
				t.Fatal(err)
			}
			cache := filepath.Join(root, ".quarkdrive-part")
			if kind == "cache-directory" {
				if err := os.Symlink(out, cache); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Mkdir(cache, 0700); err != nil {
					t.Fatal(err)
				}
			}
			relative := "output.bin"
			switch kind {
			case "partial-symlink":
				if err := os.Symlink(victim, filepath.Join(cache, "task.part")); err != nil {
					t.Fatal(err)
				}
			case "partial-hardlink":
				if err := os.Link(victim, filepath.Join(cache, "task.part")); err != nil {
					t.Fatal(err)
				}
			case "target-directory":
				if err := os.Symlink(out, filepath.Join(root, "nested")); err != nil {
					t.Fatal(err)
				}
				relative = "nested/output.bin"
			case "fifo":
				if err := makeTestFIFO(filepath.Join(cache, "task.part")); err != nil {
					t.Fatal(err)
				}
			}
			d, err := openDownloadFiles(root, relative, "task")
			if err == nil {
				defer d.Close()
				f, _, e := d.OpenPartial()
				err = e
				if f != nil {
					f.Close()
				}
			}
			if err == nil {
				t.Fatal("unsafe path accepted")
			}
			data, _ := os.ReadFile(victim)
			if string(data) != "untouched" {
				t.Fatal("victim changed")
			}
		})
	}
}
func TestDownloadFilesRetainDirectoryAndNeverOverwrite(t *testing.T) {
	root, out := t.TempDir(), t.TempDir()
	d, err := openDownloadFiles(root, "nested/result", "task")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	f, created, err := d.OpenPartial()
	if err != nil || !created {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString("verified")
	if err = os.Rename(filepath.Join(root, "nested"), filepath.Join(root, "original")); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(out, filepath.Join(root, "nested")); err != nil {
		t.Fatal(err)
	}
	if err = d.Publish(f); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "original/result"))
	if err != nil || string(data) != "verified" {
		t.Fatal("publication lost", err)
	}
	if _, err = os.Stat(filepath.Join(out, "result")); !os.IsNotExist(err) {
		t.Fatal("escaped target")
	}
	d2, err := openDownloadFiles(root, "original/result", "task2")
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	f2, _, err := d2.OpenPartial()
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	f2.WriteString("replacement")
	if err = d2.Publish(f2); err == nil {
		t.Fatal("overwrote existing file")
	}
	data, _ = os.ReadFile(filepath.Join(root, "original/result"))
	if string(data) != "verified" {
		t.Fatal("existing file changed")
	}
}

func makeTestFIFO(path string) error { return unix.Mkfifo(path, 0600) }
