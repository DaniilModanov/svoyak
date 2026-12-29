package siq

import (
	"strings"
	"testing"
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
