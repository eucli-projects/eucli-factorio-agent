package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makePNGBytes(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 32, G: 180, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png %dx%d: %v", width, height, err)
	}
	return buf.Bytes()
}

func setupTempModRepo(t *testing.T, controlLua string) string {
	t.Helper()
	root := t.TempDir()
	modDir := filepath.Join(root, "mod", "eucli-factorio-agent")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "version.json"), []byte(`{"version":"0.1.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	info := `{"name":"eucli-factorio-agent","version":"0.1.0","factorio_version":"2.1"}`
	if err := os.WriteFile(filepath.Join(modDir, "info.json"), []byte(info), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "control.lua"), []byte(controlLua), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestVerifyModStaticPassesCleanLua52(t *testing.T) {
	lua := "-- comment with // and .teleport() and & | ~ must be ignored\nlocal s = \"string with // and .teleport()\"\nlocal ok = (1 ~= 2) and math.floor(5 / 2)\n"
	root := setupTempModRepo(t, lua)
	var out, errBuf bytes.Buffer
	if code := run([]string{"--root", root}, &out, &errBuf); code != 0 {
		t.Fatalf("expected clean Lua 5.2 to pass, got code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
}

func TestVerifyModStaticNegativeProofLua53AndCheats(t *testing.T) {
	lua := "local a = 5 // 2\nlocal b = 1 << 3\nlocal c = ~a\nchar.teleport({0, 0})\n"
	root := setupTempModRepo(t, lua)
	var out, errBuf bytes.Buffer
	code := run([]string{"--root", root}, &out, &errBuf)
	if code == 0 {
		t.Fatal("expected Lua 5.3 operators and .teleport() to fail")
	}
	msg := errBuf.String()
	for _, rule := range []string{"LUA52-01", "LUA52-02", "LUA52-03", "MOD-CHEAT-01"} {
		if !strings.Contains(msg, rule) {
			t.Fatalf("expected rule %s in findings, got:\n%s", rule, msg)
		}
	}
}

func TestVerifyModStaticNegativeProofVersionAndAssets(t *testing.T) {
	root := setupTempModRepo(t, "local x = 1\n")
	if err := os.WriteFile(filepath.Join(root, "version.json"), []byte(`{"version":"0.2.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "mod", "eucli-factorio-agent", "sprite.png"), []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	code := run([]string{"--root", root}, &out, &errBuf)
	if code == 0 {
		t.Fatal("expected version mismatch and .png asset to fail")
	}
	msg := errBuf.String()
	if !strings.Contains(msg, "MOD-SSOT") || !strings.Contains(msg, "MOD-ASSET-01") {
		t.Fatalf("expected MOD-SSOT and MOD-ASSET-01, got:\n%s", msg)
	}
}

func TestVerifyModStaticAllowsValidThumbnailPNG(t *testing.T) {
	root := setupTempModRepo(t, "local x = 1\n")
	thumbPath := filepath.Join(root, "mod", "eucli-factorio-agent", "thumbnail.png")
	if err := os.WriteFile(thumbPath, makePNGBytes(t, 144, 144), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	if code := run([]string{"--root", root}, &out, &errBuf); code != 0 {
		t.Fatalf("expected valid 144x144 thumbnail.png to pass, got code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
}

func TestVerifyModStaticRejectsInvalidThumbnailAndOtherAssets(t *testing.T) {
	t.Run("oversized_512x512_thumbnail", func(t *testing.T) {
		root := setupTempModRepo(t, "local x = 1\n")
		thumbPath := filepath.Join(root, "mod", "eucli-factorio-agent", "thumbnail.png")
		if err := os.WriteFile(thumbPath, makePNGBytes(t, 512, 512), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		if code := run([]string{"--root", root}, &out, &errBuf); code == 0 {
			t.Fatal("expected 512x512 thumbnail.png to fail")
		}
		if !strings.Contains(errBuf.String(), "MOD-ASSET-01") {
			t.Fatalf("expected MOD-ASSET-01, got:\n%s", errBuf.String())
		}
	})

	t.Run("non_square_thumbnail", func(t *testing.T) {
		root := setupTempModRepo(t, "local x = 1\n")
		thumbPath := filepath.Join(root, "mod", "eucli-factorio-agent", "thumbnail.png")
		if err := os.WriteFile(thumbPath, makePNGBytes(t, 144, 100), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		if code := run([]string{"--root", root}, &out, &errBuf); code == 0 {
			t.Fatal("expected 144x100 thumbnail.png to fail")
		}
		if !strings.Contains(errBuf.String(), "MOD-ASSET-01") {
			t.Fatalf("expected MOD-ASSET-01, got:\n%s", errBuf.String())
		}
	})

	t.Run("corrupt_non_png_thumbnail", func(t *testing.T) {
		root := setupTempModRepo(t, "local x = 1\n")
		thumbPath := filepath.Join(root, "mod", "eucli-factorio-agent", "thumbnail.png")
		if err := os.WriteFile(thumbPath, []byte("not-a-valid-png"), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		if code := run([]string{"--root", root}, &out, &errBuf); code == 0 {
			t.Fatal("expected corrupt thumbnail.png to fail")
		}
		if !strings.Contains(errBuf.String(), "MOD-ASSET-01") {
			t.Fatalf("expected MOD-ASSET-01, got:\n%s", errBuf.String())
		}
	})

	t.Run("oversized_bytes_144x144_thumbnail", func(t *testing.T) {
		root := setupTempModRepo(t, "local x = 1\n")
		thumbPath := filepath.Join(root, "mod", "eucli-factorio-agent", "thumbnail.png")
		data := append(makePNGBytes(t, 144, 144), bytes.Repeat([]byte("A"), 130*1024)...)
		if err := os.WriteFile(thumbPath, data, 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		if code := run([]string{"--root", root}, &out, &errBuf); code == 0 {
			t.Fatal("expected >128KiB thumbnail.png to fail")
		}
		if !strings.Contains(errBuf.String(), "MOD-ASSET-01") {
			t.Fatalf("expected MOD-ASSET-01, got:\n%s", errBuf.String())
		}
	})

	t.Run("other_png_in_subdirectory_still_rejected", func(t *testing.T) {
		root := setupTempModRepo(t, "local x = 1\n")
		gfxDir := filepath.Join(root, "mod", "eucli-factorio-agent", "graphics")
		if err := os.MkdirAll(gfxDir, 0o755); err != nil {
			t.Fatal(err)
		}
		spritePath := filepath.Join(gfxDir, "sprite.png")
		if err := os.WriteFile(spritePath, makePNGBytes(t, 144, 144), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		if code := run([]string{"--root", root}, &out, &errBuf); code == 0 {
			t.Fatal("expected graphics/sprite.png to fail")
		}
		if !strings.Contains(errBuf.String(), "MOD-ASSET-01") {
			t.Fatalf("expected MOD-ASSET-01, got:\n%s", errBuf.String())
		}
	})
}
