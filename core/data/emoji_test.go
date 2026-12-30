package data

import (
	"io/fs"
	"testing"

	"github.com/owncast/owncast/models"
)

type stubDirEntry struct {
	name string
}

func (s stubDirEntry) Name() string               { return s.name }
func (s stubDirEntry) IsDir() bool                { return false }
func (s stubDirEntry) Type() fs.FileMode          { return 0 }
func (s stubDirEntry) Info() (fs.FileInfo, error) { return nil, nil }

func TestFormatEmojiEntryUsesSlashURLs(t *testing.T) {
	entry := formatEmojiEntry("/img/emoji", "09梦限大/01 阿拉蕾呜哇_cover.png", stubDirEntry{
		name: "01 阿拉蕾呜哇_cover.png",
	})

	if entry.URL != "/img/emoji/09梦限大/01 阿拉蕾呜哇_cover.png" {
		t.Fatalf("unexpected URL: %q", entry.URL)
	}
	if entry.Name != "09梦限大-阿拉蕾呜哇" {
		t.Fatalf("unexpected shortcode name: %q", entry.Name)
	}
	if !entry.Cover {
		t.Fatal("expected cover flag to be true")
	}

	rootEntry := formatEmojiEntry("/img/emoji", "0001.png", stubDirEntry{name: "0001.png"})
	if rootEntry.URL != "/img/emoji/0001.png" || rootEntry.Name != "0001" || rootEntry.Cover {
		t.Fatalf("unexpected root entry: %+v", rootEntry)
	}

	multiDot := formatEmojiEntry("/img/emoji", "pack/02 a.b.png", stubDirEntry{name: "02 a.b.png"})
	if multiDot.Name != "pack-a.b" || multiDot.URL != "/img/emoji/pack/02 a.b.png" {
		t.Fatalf("unexpected multi-dot entry: %+v", multiDot)
	}
}

func TestMarshalEmojiListStableETag(t *testing.T) {
	list := []models.CustomEmoji{
		{Name: "test", URL: "/img/emoji/test.png"},
	}
	payload1, etag1, err := marshalEmojiList(list)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	payload2, etag2, err := marshalEmojiList(list)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	if string(payload1) != string(payload2) || etag1 != etag2 {
		t.Fatalf("expected deterministic output, got %q/%q vs %q/%q", payload1, etag1, payload2, etag2)
	}
	if len(payload1) == 0 || payload1[len(payload1)-1] != '\n' {
		t.Fatalf("expected trailing newline in payload: %q", payload1)
	}
}
