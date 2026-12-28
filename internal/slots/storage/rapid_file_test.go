package storage

import (
	"bytes"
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
	if err != nil || len(parsedSimple) != 2 || parsedSimple[0].MD5 != md5Hex || parsedSimple[1].GCID != gcidHex {
		t.Fatalf("ParseRapidManifest(simple) failed: %+v err=%v", parsedSimple, err)
	}
}
