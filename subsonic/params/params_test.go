package params

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"umbasa.net/seraph/subsonic/specid"
)

func testParams(t *testing.T) Params {
	t.Helper()
	r, err := http.NewRequest("GET", "http://example.com/rest/ping?u=a&p=secret&v=1&b=true&t=1700000000000&id=al-6650f1c9a1f2e3d4c5b6&multi=1&multi=2", nil)
	if err != nil {
		t.Fatal(err)
	}
	return New(r)
}

func TestGetAndVariants(t *testing.T) {
	p := testParams(t)

	got, err := p.Get("v")
	if err != nil || got != "1" {
		t.Errorf("Get(v) = %q, %v", got, err)
	}
	if _, err := p.Get("missing"); err != ErrNoValues {
		t.Errorf("Get(missing) err = %v, want ErrNoValues", err)
	}

	got = p.GetOr("missing", "or")
	if got != "or" {
		t.Errorf("GetOr(missing) = %q, want or", got)
	}

	got, err = p.GetFirst("missing", "p")
	if err != nil || got != "secret" {
		t.Errorf("GetFirst = %q, %v", got, err)
	}
	got = p.GetFirstOr("or", "missing", "v")
	if got != "1" {
		t.Errorf("GetFirstOr = %q, want 1", got)
	}

	list, err := p.GetList("multi")
	if err != nil || len(list) != 2 || list[0] != "1" || list[1] != "2" {
		t.Errorf("GetList(multi) = %v, %v", list, err)
	}
}

func TestTypedGetters(t *testing.T) {
	p := testParams(t)

	i, err := p.GetInt("v")
	if err != nil || i != 1 {
		t.Errorf("GetInt(v) = %d, %v", i, err)
	}
	if p.GetOrInt("missing", 42) != 42 {
		t.Error("GetOrInt(missing) != default")
	}

	b, err := p.GetBool("b")
	if err != nil || !b {
		t.Errorf("GetBool(b) = %v, %v", b, err)
	}

	ts, err := p.GetTime("t")
	if err != nil || !ts.Equal(time.UnixMilli(1700000000000)) {
		t.Errorf("GetTime(t) = %v, %v", ts, err)
	}

	id, err := p.GetID("id")
	if err != nil {
		t.Fatalf("GetID(id): %v", err)
	}
	if id.Type != specid.Album || id.String() != "al-6650f1c9a1f2e3d4c5b6" {
		t.Errorf("GetID(id) = %v, %v", id, id.String())
	}
	if _, err := p.GetID("missing"); err != ErrNoValues {
		t.Errorf("GetID(missing) err = %v, want ErrNoValues", err)
	}
	if _, err := p.GetID("not-an-id"); err == nil {
		t.Error("GetID(not-an-id) unexpectedly succeeded")
	}
	if got := p.GetOrID("missing", specid.ID{}); got.String() != "" {
		t.Errorf("GetOrID(missing) = %q, want empty", got.String())
	}
}

func TestNewMergesFormValues(t *testing.T) {
	form := url.Values{"fromForm": []string{"yes"}}
	r, err := http.NewRequest("POST", "http://example.com/rest/x?fromQuery=1", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	p := New(r)
	if got := p.GetOr("fromForm", ""); got != "yes" {
		t.Errorf("fromForm = %q, want yes", got)
	}
	if got := p.GetOr("fromQuery", ""); got != "1" {
		t.Errorf("fromQuery = %q, want 1", got)
	}
}
