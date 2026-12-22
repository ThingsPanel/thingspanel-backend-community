package api

import "testing"

func TestCommunityUploadTypes(t *testing.T) {
	for _, f := range []string{"firmware.bin", "archive.zip", "image.png"} {
		if validateFileType(f, "upgradePackage") == nil {
			t.Errorf("retired upload accepted: %s", f)
		}
	}
	for typ, file := range map[string]string{"image": "logo.png", "importBatch": "data.csv", "d_plugin": "plugin.zip"} {
		if err := validateFileType(file, typ); err != nil {
			t.Errorf("%s upload rejected: %v", typ, err)
		}
	}
}
