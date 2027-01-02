package siq

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"svoyak/internal/entity"
)

func TestParseNormalizesNumberSet(t *testing.T) {
	t.Parallel()
	const xml = `<?xml version="1.0" encoding="utf-8"?>
<package name="p" version="5">
  <rounds><round name="r"><themes><theme name="t"><questions>
    <question price="100" type="secret">
      <params>
        <param name="price" type="numberSet"><numberSet minimum="500" maximum="100" step="-100" /></param>
      </params>
    </question>
  </questions></theme></themes></round></rounds>
</package>`
	p, err := Parse(strings.NewReader(xml))
	if err != nil {
		t.Fatal(err)
	}
	ns := p.Rounds[0].Themes[0].Questions[0].Param("price").NumberSet
	if ns == nil {
		t.Fatal("numberSet not parsed")
	}
	if ns.Minimum != 100 || ns.Maximum != 500 || ns.Step != 0 {
		t.Errorf("got %+v, want {Minimum:100 Maximum:500 Step:0}", *ns)
	}
}

func TestValidateExamplePackages(t *testing.T) {
	t.Parallel()
	for _, f := range examplePacks(t) {
		a, err := Open(f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if err := a.Package.Validate(); err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
		}
		if err := a.Close(); err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
		}
	}
}

// TestValidateStandartFromXML parses round types as SIGame writes them.
func TestValidateStandartFromXML(t *testing.T) {
	t.Parallel()
	const xml = `<?xml version="1.0" encoding="utf-8"?>
<package name="p" version="5"><rounds>
  <round name="Первый" type="standart"><themes><theme name="t"><questions>
    <question price="100"><params><param name="question" type="content"><item>?</item></param></params>
    <right><answer>!</answer></right></question>
  </questions></theme></themes></round>
  <round name="Финал" type="final"><themes><theme name="f"><questions>
    <question price="0"><params><param name="question" type="content"><item>?</item></param></params>
    <right><answer>!</answer></right></question>
  </questions></theme></themes></round>
</rounds></package>`
	p, err := Parse(strings.NewReader(xml))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("SIGame package with type=standart rejected: %v", err)
	}
	if p.Rounds[0].IsFinal() || !p.Rounds[1].IsFinal() {
		t.Errorf("IsFinal = %v, %v; want false, true", p.Rounds[0].IsFinal(), p.Rounds[1].IsFinal())
	}
}

// TestOpenRejects: a file that is not a pack is an error, not a crash.
func TestOpenRejects(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "text.siq")
	if err := os.WriteFile(path, []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, filepath.Join(dir, "none.siq")} {
		if _, err := Open(p); err == nil || !strings.Contains(err.Error(), p) {
			t.Errorf("open %s: err = %v, want it to name the file", p, err)
		}
	}
	if _, err := Read(strings.NewReader("text"), 4); !errors.Is(err, zip.ErrFormat) {
		t.Errorf("read: err = %v, want %v", err, zip.ErrFormat)
	}
}

func TestOpenMedia(t *testing.T) {
	t.Parallel()
	a := openPack(t, `<package name="p"/>`, "png")
	picture := entity.Item{Type: entity.ItemImage, IsRef: true, Value: "a.png"}
	rc, err := a.OpenMedia(picture)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(rc)
	if err = errors.Join(err, rc.Close()); err != nil || string(data) != "png" {
		t.Errorf("read %q, %v; want the picture", data, err)
	}

	if _, err := a.OpenMedia(entity.Item{Value: "a.png"}); !errors.Is(err, errNotMedia) {
		t.Errorf("text: err = %v, want %v", err, errNotMedia)
	}
	picture.Value = "none.png"
	const missing = MediaNotFoundError("Images/none.png")
	if _, err := a.OpenMedia(picture); !errors.Is(err, missing) {
		t.Errorf("missing file: err = %v, want %v", err, missing)
	}
}
