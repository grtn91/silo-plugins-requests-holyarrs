package router

import (
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"google.golang.org/protobuf/types/known/structpb"
)

func parse(t *testing.T, cfg map[string]any) Connection {
	t.Helper()
	rc := &pluginv1.RouterConnection{Id: "c1", BaseUrl: " http://h:1/ ", ApiKey: "k"}
	if cfg != nil {
		s, err := structpb.NewStruct(cfg)
		if err != nil {
			t.Fatal(err)
		}
		rc.Config = s
	}
	return connectionFromRouter(rc)
}

func TestConnectionDefaults(t *testing.T) {
	for _, cfg := range []map[string]any{nil, {}} {
		c := parse(t, cfg)
		if c.Supports4K || !c.AutoApprove || c.HDQuality != "standard" || c.FourKQuality != "4k" || len(c.FieldErrors()) != 0 {
			t.Fatalf("defaults = %+v", c)
		}
	}
}

func TestConnectionParsesEveryField(t *testing.T) {
	c := parse(t, map[string]any{"supports_4k": true, "auto_approve": "false", "hd_quality": " own-hd ", "fourk_quality": "own-uhd"})
	if !c.Supports4K || c.AutoApprove || c.QualityFor(false) != "own-hd" || c.QualityFor(true) != "own-uhd" || len(c.FieldErrors()) != 0 {
		t.Fatalf("parsed = %+v errs %v", c, c.FieldErrors())
	}
}

func TestConnectionFieldErrors(t *testing.T) {
	cases := map[string]map[string]any{
		"supports_4k":   {"supports_4k": 3.0},
		"auto_approve":  {"auto_approve": "sometimes"},
		"hd_quality":    {"hd_quality": "own-UPPER"},
		"fourk_quality": {"fourk_quality": "own-" + "abcdefghijklmnopqrstu"}, // 21 chars
	}
	for key, cfg := range cases {
		if errs := parse(t, cfg).FieldErrors(); errs[key] == "" {
			t.Fatalf("%s: errs = %v", key, errs)
		}
	}
	if errs := parse(t, map[string]any{"hd_quality": "4k"}).FieldErrors(); errs["hd_quality"] == "" {
		t.Fatal("HD on the 4K line accepted")
	}
	if errs := parse(t, map[string]any{"supports_4k": true, "fourk_quality": "standard"}).FieldErrors(); errs["fourk_quality"] == "" {
		t.Fatal("4K on the standard line accepted")
	}
	if errs := parse(t, map[string]any{"supports_4k": true, "hd_quality": "own-a", "fourk_quality": "own-a"}).FieldErrors(); errs["fourk_quality"] == "" {
		t.Fatal("same line for HD and 4K accepted")
	}
	// 4K settings do not matter while 4K is off.
	if errs := parse(t, map[string]any{"fourk_quality": "standard"}).FieldErrors(); len(errs) != 0 {
		t.Fatalf("errs = %v", errs)
	}
}

func TestCheckBaseURL(t *testing.T) {
	for u, ok := range map[string]bool{
		"http://holyarrs:8080": true, "https://h.example.com/holyarrs": true,
		"": false, "holyarrs:8080": false, "ftp://h": false, "http://u:p@h": false, "http://h/?x=1": false, "http://h/#f": false, "http://": false,
	} {
		if (checkBaseURL(u) == nil) != ok {
			t.Errorf("%q: want ok=%v", u, ok)
		}
	}
}
