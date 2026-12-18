package phoneboxplugin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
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
	for _, priority := range []string{
		"diagnostic.status", "diagnostic.findings.critical", "diagnostic.findings.warning",
		"memory.used", "memory.total", "system.memory.used_percent", "system.memory.used_bytes",
	} {
		if !strings.Contains(js, "'"+priority+"'") {
			t.Fatalf("widget does not prioritize important metric %q", priority)
		}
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


func TestPhoneBoxPluginPackageFitsUpstreamLimits(t *testing.T) {
	dir := bundleDir(t)
	if filepath.Base(dir) != "soptraz-signal" {
		t.Fatalf("plugin folder = %q, want folder name equal to manifest id", filepath.Base(dir))
	}
	var fileCount int
	var totalBytes int64
	err := filepath.WalkDir(dir, func(filePath string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("plugin package contains symlink %q", filePath)
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("plugin package contains non-regular file %q", filePath)
		}
		fileCount++
		if fileCount > 100 {
			return fmt.Errorf("plugin package exceeds 100 files")
		}
		if info.Size() > 512*1024 {
			return fmt.Errorf("plugin package file %q exceeds 512 KiB", filePath)
		}
		relative, err := filepath.Rel(dir, filePath)
		if err != nil {
			return err
		}
		slashPath := filepath.ToSlash(relative)
		if !utf8.ValidString(slashPath) {
			return fmt.Errorf("plugin package path %q is not UTF-8", slashPath)
		}
		switch {
		case slashPath == "plugin.json":
			if info.Size() > 32*1024 {
				return fmt.Errorf("plugin.json exceeds 32 KiB")
			}
		case strings.HasPrefix(slashPath, "locales/"):
			if info.Size() > 16*1024 {
				return fmt.Errorf("locale %q exceeds 16 KiB", slashPath)
			}
		case slashPath == "icon.svg":
			if info.Size() > 64*1024 {
				return fmt.Errorf("plugin icon exceeds 64 KiB")
			}
		case filepath.Ext(slashPath) == ".html",
			filepath.Ext(slashPath) == ".css",
			filepath.Ext(slashPath) == ".js",
			filepath.Ext(slashPath) == ".json",
			filepath.Ext(slashPath) == ".svg",
			filepath.Ext(slashPath) == ".png",
			filepath.Ext(slashPath) == ".webp",
			filepath.Ext(slashPath) == ".jpg",
			filepath.Ext(slashPath) == ".woff2",
			strings.HasPrefix(slashPath, "README"),
			strings.HasPrefix(slashPath, "LICENSE"),
			strings.HasSuffix(slashPath, ".md"):
		default:
			return fmt.Errorf("plugin package contains unsupported file %q", slashPath)
		}
		totalBytes += info.Size()
		if totalBytes > 2*1024*1024 {
			return fmt.Errorf("plugin package exceeds 2 MiB")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if fileCount == 0 {
		t.Fatal("plugin package is empty")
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
