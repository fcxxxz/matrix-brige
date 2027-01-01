package msgconv

import (
	"bytes"
	"context"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/duo/matrix-pylon/pkg/onebot"
	_ "github.com/mattn/go-sqlite3"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

type testFaceBot struct {
	bridgev2.MatrixAPI
	uploads int
}

func (b *testFaceBot) UploadMedia(_ context.Context, room id.RoomID, data []byte, name, mime string) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	b.uploads++
	if room != "" || mime != "image/png" {
		return "", nil, os.ErrInvalid
	}
	if name == "s361.png" && bytes.HasPrefix(data, []byte("\x89PNG")) {
		return "mxc://example.org/laugh", nil, nil
	}
	if name != "s277.png" || string(data) != "sample" {
		return "", nil, os.ErrInvalid
	}
	return "mxc://example.org/dog", nil, nil
}
func TestQQFace(t *testing.T) {
	db, err := dbutil.NewWithDialect(":memory:", "sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	defer db.RawDB.Close()
	if _, err = db.RawDB.Exec("CREATE TABLE kv_store(bridge_id TEXT,key TEXT,value TEXT,PRIMARY KEY(bridge_id,key))"); err != nil {
		t.Fatal(err)
	}
	bot := &testFaceBot{}
	mc := NewMessageConverter(&bridgev2.Bridge{Bot: bot, DB: database.New("", database.MetaTypes{}, db)})
	mc.faces.dir = t.TempDir()
	if err = os.WriteFile(filepath.Join(mc.faces.dir, "s277.png"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	conv := func(segs ...onebot.ISegment) *event.MessageEventContent {
		return mc.OnebotToMatrix(context.Background(), &onebot.Client{}, nil, nil, &onebot.Message{Message: segs}).Parts[0].Content
	}
	dog := onebot.NewFace("277")
	plain := conv(dog)
	if plain.Format != event.FormatHTML || !strings.Contains(plain.FormattedBody, `data-mx-emoticon src="mxc://example.org/dog"`) || plain.Body != "🐶[汪汪]" {
		t.Fatalf("single: %+v", plain)
	}
	dog.Data["id"] = float64(277)
	mixed := conv(onebot.NewText("🐶[汪汪] <a>\n"), dog, dog, onebot.NewText(" /汪汪"))
	if strings.Count(mixed.FormattedBody, "<img ") != 2 || !strings.HasPrefix(mixed.FormattedBody, "🐶[汪汪] &lt;a&gt;<br/>") || !strings.HasSuffix(mixed.FormattedBody, " /汪汪") || bot.uploads != 1 {
		t.Fatalf("mixed: %+v uploads %d", mixed, bot.uploads)
	}
	if got := conv(onebot.NewFace("361")); got.Body != "[狗狗笑哭]" || !strings.Contains(got.FormattedBody, "mxc://example.org/laugh") {
		t.Fatal(got)
	}
	if got := conv(onebot.NewFace("9999")); got.Body != "[表情9999]" || got.FormattedBody != "" {
		t.Fatal(got)
	}
	if got := nodeText([]any{map[string]any{"type": "face", "data": map[string]any{"id": 277}}}); got != "🐶[汪汪]" {
		t.Fatal(got)
	}
}

func TestBundledQQFaces(t *testing.T) {
	assets, err := builtInFaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(assets.File) < 470 {
		t.Fatal(len(assets.File))
	}
	store := faceStore{dir: filepath.Join(t.TempDir(), "no-import")}
	for _, entry := range assets.File {
		data, err := store.read(entry.Name)
		if err != nil {
			t.Fatal(entry.Name, err)
		}
		if _, err = png.Decode(bytes.NewReader(data)); err != nil {
			t.Fatal(entry.Name, err)
		}
	}
	for _, name := range []string{"s277.png", "s544.png"} {
		data, err := fs.ReadFile(assets, name)
		if err != nil || !bytes.Contains(data, []byte("acTL")) {
			t.Fatalf("expected animated %s", name)
		}
	}
}

func TestNewYearFace(t *testing.T) {
	store := faceStore{dir: t.TempDir()}
	for _, name := range []string{"536", "538", "539", "540", "541", "542", "543"} {
		data, err := store.read("s" + name + ".png")
		if err != nil || !bytes.Contains(data, []byte("acTL")) {
			t.Fatal(name, err)
		}
		if _, err = png.Decode(bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	}
	if onebotFaceName("536", nil) != "秋秋跨年" {
		t.Fatal("missing label")
	}
}
