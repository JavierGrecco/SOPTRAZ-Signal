package phoneboxplugin

import (
	"bytes"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

type pluginManifest struct {
	API         int    `json:"api"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Author      string `json:"author"`
	License     string `json:"license"`
	MinPhoneBox string `json:"minPhoneBox"`
	Homepage    string `json:"homepage"`
	Icon        string `json:"icon"`
	Reads       struct {
		Push  []string `json:"push"`
		State []string `json:"state"`
	} `json:"reads"`
	Locales []string `json:"locales"`
	Widgets []struct {
		ID      string   `json:"id"`
		Name    string   `json:"name"`
		Desc    string   `json:"desc"`
		HTML    string   `json:"html"`
		CSS     []string `json:"css"`
		JS      []string `json:"js"`
		W       int      `json:"w"`
		H       int      `json:"h"`
		MinW    int      `json:"minW"`
		MinH    int      `json:"minH"`
		Options []struct {
			Key     string          `json:"key"`
			Label   string          `json:"label"`
			Type    string          `json:"type"`
			Default json.RawMessage `json:"default"`
		} `json:"options"`
	} `json:"widgets"`
}

func bundleDir(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "integrations", "phonebox", "plugin", "soptraz-signal")
}

func readBundleFile(t *testing.T, dir, name string, maxBytes int64) []byte {
	t.Helper()
	cleanName := path.Clean(name)
	if path.IsAbs(name) || cleanName != name || cleanName == ".." ||
		strings.HasPrefix(cleanName, "../") || strings.Contains(name, "\\") {
		t.Fatalf("unsafe plugin path %q", name)
	}
	filePath := filepath.Join(dir, filepath.FromSlash(name))
	data, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read plugin file %q: %v", name, err)
	}
	if int64(len(data)) > maxBytes {
		t.Fatalf("plugin file %q exceeds %d bytes", name, maxBytes)
	}
	return data
}

func TestPhoneBoxPluginManifestDeclaresOnlyFleetPush(t *testing.T) {
	dir := bundleDir(t)
	raw := readBundleFile(t, dir, "plugin.json", 32*1024)

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var manifest pluginManifest
	if err := decoder.Decode(&manifest); err != nil {
		t.Fatalf("decode plugin manifest: %v", err)
	}
	if manifest.API != 1 || manifest.ID != "soptraz-signal" || manifest.Version != "0.1.0" {
		t.Fatalf("unexpected plugin identity/API: %+v", manifest)
	}
	if manifest.Name == "" || manifest.Description == "" || manifest.Author == "" || manifest.License != "SEE LICENSE" {
		t.Fatalf("manifest metadata is incomplete or license notice changed: %+v", manifest)
	}
	if manifest.MinPhoneBox != "0.11.7" {
		t.Fatalf("minPhoneBox = %q, want conservative 0.11.7 pin", manifest.MinPhoneBox)
	}
	if len(manifest.Reads.Push) != 1 || manifest.Reads.Push[0] != "soptraz.signal.fleet" {
		t.Fatalf("plugin push permissions = %v, want only soptraz.signal.fleet", manifest.Reads.Push)
	}
	if len(manifest.Reads.State) != 0 {
		t.Fatalf("plugin must not request PhoneBox state reads: %v", manifest.Reads.State)
	}
	if len(manifest.Widgets) != 1 || manifest.Widgets[0].ID != "fleet" {
		t.Fatalf("unexpected plugin widgets: %+v", manifest.Widgets)
	}
	if len(manifest.Locales) != 1 || manifest.Locales[0] != "en" {
		t.Fatalf("unexpected plugin locales: %v", manifest.Locales)
	}

	widget := manifest.Widgets[0]
	for _, name := range append([]string{manifest.Icon, widget.HTML}, append(widget.CSS, widget.JS...)...) {
		if name == "" {
			t.Fatal("manifest contains an empty asset path")
		}
		_ = readBundleFile(t, dir, name, 512*1024)
	}
	for _, option := range widget.Options {
		switch option.Type {
		case "text", "bool":
		default:
			t.Fatalf("widget option %q has unsupported stage-1 type %q", option.Key, option.Type)
		}
	}
	license := string(readBundleFile(t, dir, "LICENSE", 8*1024))
	if !strings.Contains(license, "No license grant is made") {
		t.Fatal("LICENSE notice must not imply a licence grant")
	}
}

func TestPhoneBoxPluginUsesTextRenderingAndNoActiveCapabilities(t *testing.T) {
	dir := bundleDir(t)
	html := strings.ToLower(string(readBundleFile(t, dir, "fleet.html", 512*1024)))
	css := strings.ToLower(string(readBundleFile(t, dir, "fleet.css", 512*1024)))
	js := strings.ToLower(string(readBundleFile(t, dir, "fleet.js", 512*1024)))

	for _, forbidden := range []string{"<base", "<meta", "<link", "<iframe", "<object", "<embed", "<form", "@import"} {
		if strings.Contains(html, forbidden) || strings.Contains(css, forbidden) {
			t.Fatalf("plugin document contains forbidden markup/CSS token %q", forbidden)
		}
	}
	if !strings.Contains(js, "phonebox.on('push'") || !strings.Contains(js, "soptraz.signal.fleet") {
		t.Fatal("plugin does not subscribe to the declared fleet push key")
	}
	if !strings.Contains(js, "textcontent") || !strings.Contains(js, "createtextnode") {
		t.Fatal("plugin must render pushed data as text")
	}
	for _, forbidden := range []string{
		"innerhtml", "insertadjacenthtml", "eval(", "new function",
		"fetch(", "xmlhttprequest", "websocket", "eventsource",
		"localstorage", "sessionstorage", "indexeddb", "document.cookie",
		"window.open", "location.href", "phonebox.api",
	} {
		if strings.Contains(js, forbidden) {
			t.Fatalf("plugin script contains forbidden active capability or unsafe rendering %q", forbidden)
		}
	}
}

func TestPhoneBoxPluginLocaleAndDocumentationArePresent(t *testing.T) {
	dir := bundleDir(t)
	locale := readBundleFile(t, dir, "locales/en.json", 16*1024)
	var decoded map[string]any
	if err := json.Unmarshal(locale, &decoded); err != nil {
		t.Fatalf("decode English locale: %v", err)
	}
	if decoded["name"] != "SOPTRAZ Signal" {
		t.Fatalf("locale name = %v", decoded["name"])
	}
	for _, key := range []string{"widgets.fleet.name", "ui.unavailable", "ui.no_data"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("flat locale key %q is missing", key)
		}
	}
	if _, nested := decoded["ui"]; nested {
		t.Fatal("plugin locale keys must be flat, not nested")
	}
	for _, relative := range []string{
		filepath.Join("..", "..", "..", "docs", "PHONEBOX_WIDGET.md"),
		filepath.Join("..", "..", "..", "integrations", "phonebox", "plugin", "soptraz-signal", "README.md"),
	} {
		content, err := os.ReadFile(relative)
		if err != nil {
			t.Fatalf("read integration documentation %q: %v", relative, err)
		}
		if len(content) == 0 {
			t.Fatalf("integration documentation %q is empty", relative)
		}
	}
}
