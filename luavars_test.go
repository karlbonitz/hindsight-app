package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// The shape WoW writes: CRLF, no indentation, `-- [n]` comments on sequence entries.
const wowFile = "\r\nHindsightDB = {\r\n" +
	"[\"history\"] = {\r\n[1448] = {\r\n[\"n\"] = 2,\r\n[\"eff\"] = {\r\n120, -- [1]\r\n95, -- [2]\r\n},\r\n},\r\n},\r\n" +
	"[\"settings\"] = {\r\n[\"hud\"] = true,\r\n[\"hudScale\"] = 1.2,\r\n[\"contribute\"] = true,\r\n[\"hudLocked\"] = false,\r\n},\r\n" +
	"[\"installId\"] = \"5e1f2a9c03b7d486\",\r\n[\"seq\"] = 2,\r\n" +
	"[\"outbox\"] = {\r\n" +
	"{\r\n[\"t\"] = \"q\",\r\n[\"id\"] = 1,\r\n[\"q\"] = 95121,\r\n[\"title\"] = \"Quote \\\"this\\\" \\\\ path\\nnext\",\r\n" +
	"[\"clock\"] = 24.17300000000978,\r\n[\"neg\"] = -1,\r\n[\"exp\"] = 1e+15,\r\n" +
	"[\"prog\"] = {\r\n{\r\n40, -- [1]\r\n1, -- [2]\r\n1, -- [3]\r\n}, -- [1]\r\n},\r\n" +
	"[\"drops\"] = {\r\n[2] = {\r\n[\"src\"] = {\r\n[\"Defias Thug\"] = 3,\r\n},\r\n},\r\n},\r\n" +
	"}, -- [1]\r\n" +
	"{\r\n[\"t\"] = \"lvl\",\r\n[\"id\"] = 2,\r\n[\"secs\"] = 1800,\r\n}, -- [2]\r\n" +
	"},\r\n}\r\nOtherAddonDB = nil\r\n"

func TestParseWoWFile(t *testing.T) {
	vars, err := ParseSavedVariables([]byte(wowFile))
	if err != nil {
		t.Fatal(err)
	}
	db := vars["HindsightDB"].(map[string]any)
	if db["installId"] != "5e1f2a9c03b7d486" {
		t.Fatalf("installId = %v", db["installId"])
	}
	settings := db["settings"].(map[string]any)
	if settings["hud"] != true || settings["hudLocked"] != false || settings["hudScale"] != 1.2 {
		t.Fatalf("settings = %v", settings)
	}
	outbox := db["outbox"].([]any)
	if len(outbox) != 2 {
		t.Fatalf("outbox has %d records", len(outbox))
	}
	first := outbox[0].(map[string]any)
	if first["title"] != "Quote \"this\" \\ path\nnext" {
		t.Fatalf("title = %q", first["title"])
	}
	if first["clock"] != 24.17300000000978 || first["neg"] != -1.0 || first["exp"] != 1e15 {
		t.Fatalf("numbers = %v %v %v", first["clock"], first["neg"], first["exp"])
	}
	// Sequences become arrays; sparse numeric keys stay an object.
	got, _ := json.Marshal(map[string]any{"prog": first["prog"], "drops": first["drops"]})
	want := `{"drops":{"2":{"src":{"Defias Thug":3}}},"prog":[[40,1,1]]}`
	if string(got) != want {
		t.Fatalf("json = %s, want %s", got, want)
	}
	history := db["history"].(map[string]any)["1448"].(map[string]any)
	if eff := history["eff"].([]any); len(eff) != 2 || eff[1] != 95.0 {
		t.Fatalf("history eff = %v", eff)
	}
	if _, ok := vars["OtherAddonDB"]; !ok || vars["OtherAddonDB"] != nil {
		t.Fatalf("OtherAddonDB = %v", vars["OtherAddonDB"])
	}
}

func TestParseOtherSyntax(t *testing.T) {
	src := "X = { a = 1; b = 'single \\065', [[long\nstring]], [==[more]==], 0x1F, true, nil, [\"k\"]=--[[ block ]] 2 }\n"
	vars, err := ParseSavedVariables([]byte("\xEF\xBB\xBF" + src))
	if err != nil {
		t.Fatal(err)
	}
	x := vars["X"].(map[string]any)
	if x["a"] != 1.0 || x["b"] != "single A" || x["1"] != "long\nstring" || x["2"] != "more" || x["3"] != 31.0 || x["4"] != true || x["k"] != 2.0 {
		t.Fatalf("parsed %v", x)
	}
}

func TestParseErrors(t *testing.T) {
	for _, src := range []string{
		"X = {",
		"X = \"unterminated",
		"X = { [1] 2 }",
		"X = 1 2",
		"= 5",
		"X = {" + strings.Repeat("{", 300) + strings.Repeat("}", 300) + "}",
	} {
		if _, err := ParseSavedVariables([]byte(src)); err == nil {
			t.Errorf("expected an error for %q", src)
		}
	}
}

func TestEmptyTableIsEmptyArray(t *testing.T) {
	vars, err := ParseSavedVariables([]byte("D = { [\"outbox\"] = {\r\n},\r\n}"))
	if err != nil {
		t.Fatal(err)
	}
	if out := vars["D"].(map[string]any)["outbox"].([]any); len(out) != 0 {
		t.Fatalf("outbox = %v", out)
	}
}
