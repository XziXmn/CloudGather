package storage

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func TestRapidManifestAndHashCalculation(t *testing.T) {
	payload := bytes.Repeat([]byte("cirro-rapid-block-"), 128)
	md5Hex, gcidHex, err := CalculateFileHashes(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	if len(md5Hex) != 32 || md5Hex != strings.ToLower(md5Hex) {
		t.Fatalf("unexpected md5: %q", md5Hex)
	}
	if len(gcidHex) != 40 || gcidHex != strings.ToUpper(gcidHex) {
		t.Fatalf("unexpected gcid: %q", gcidHex)
	}

	entries := []RapidFileEntry{
		{Path: "/movies/Demo.mkv", Name: "Demo.mkv", Size: int64(len(payload)), MD5: md5Hex, GCID: gcidHex},
	}
	casJSON, err := EncodeRapidCAS(entries, "测试库")
	if err != nil {
		t.Fatal(err)
	}
	parsedCAS, err := ParseRapidManifest(casJSON)
	if err != nil || len(parsedCAS) != 1 || parsedCAS[0].MD5 != md5Hex || parsedCAS[0].GCID != gcidHex {
		t.Fatalf("ParseRapidManifest(CAS) failed: %+v err=%v", parsedCAS, err)
	}

	lines := EncodeRapidLines(entries)
	parsedLines, err := ParseRapidManifest(lines)
	if err != nil || len(parsedLines) != 1 || parsedLines[0].MD5 != md5Hex || parsedLines[0].GCID != gcidHex {
		t.Fatalf("ParseRapidManifest(lines) failed: %+v err=%v", parsedLines, err)
	}

	parsedSimple, err := ParseRapidManifest(md5Hex + "#4096#test.mkv\n" + gcidHex + "#8192#gy.mkv")
	if err != nil || len(parsedSimple) != 2 || parsedSimple[0].MD5 != md5Hex || parsedSimple[1].GCID != gcidHex || parsedSimple[1].SHA1 != strings.ToLower(gcidHex) {
		t.Fatalf("ParseRapidManifest(simple) failed: %+v err=%v", parsedSimple, err)
	}

	// 0-byte GCID must match single SHA1("") = DA39A3EE5E6B4B0D3255BFEF95601890AFD80709
	emptyMD5, emptyGCID, err := CalculateFileHashes(bytes.NewReader(nil), 0)
	if err != nil || emptyMD5 != "d41d8cd98f00b204e9800998ecf8427e" || emptyGCID != "DA39A3EE5E6B4B0D3255BFEF95601890AFD80709" {
		t.Fatalf("unexpected 0-byte hashes: md5=%q gcid=%q err=%v", emptyMD5, emptyGCID, err)
	}

	// p123client 123://name|size|md5?flag with '|' in filename
	p123Link := "123://Movie | 4K.mkv|2048|" + md5Hex + "?1-0"
	parsed123, err := ParseRapidManifest(p123Link)
	if err != nil || len(parsed123) != 1 || parsed123[0].Name != "Movie | 4K.mkv" || parsed123[0].MD5 != md5Hex {
		t.Fatalf("ParseRapidManifest(123://) failed: %+v err=%v", parsed123, err)
	}

	// Filename containing '#' in 3-part format must stay intact
	hashName := md5Hex + "#1024#Ep #1 Special.mkv"
	parsedHashName, err := ParseRapidManifest(hashName)
	if err != nil || len(parsedHashName) != 1 || parsedHashName[0].Name != "Ep #1 Special.mkv" {
		t.Fatalf("ParseRapidManifest(hash in name) failed: %+v err=%v", parsedHashName, err)
	}

	// Base64 encoded text lines
	b64Lines := base64.StdEncoding.EncodeToString([]byte(hashName))
	parsedB64, err := ParseRapidManifest(b64Lines)
	if err != nil || len(parsedB64) != 1 || parsedB64[0].Name != "Ep #1 Special.mkv" {
		t.Fatalf("ParseRapidManifest(b64 lines) failed: %+v err=%v", parsedB64, err)
	}

	// commonPath JSON prefix
	cpJSON := `{"commonPath":"Anime/2026","files":[{"name":"EP01.mkv","size":100,"md5":"` + md5Hex + `"}]}`
	parsedCP, err := ParseRapidManifest(cpJSON)
	if err != nil || len(parsedCP) != 1 || parsedCP[0].Path != "Anime/2026/EP01.mkv" {
		t.Fatalf("ParseRapidManifest(commonPath) failed: %+v err=%v", parsedCP, err)
	}
}
