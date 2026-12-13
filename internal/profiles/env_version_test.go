package profiles

import "testing"

func TestGeminiAPIVersion(t *testing.T) {
	env := Paths["gemini"][0]
	old := "# preserve\nKEEP=yes\nexport GOOGLE_GENAI_API_VERSION='old'\ngoogle_genai_api_version=old\n"
	patch := "EXTRA=yes\nGOOGLE_GENAI_API_VERSION=overlay\nGoogle_Genai_Api_Version=overlay\n"
	for _, tc := range []struct{ mode, address, base, version string }{
		{"gateway", gateway, gateway, ""},
		{"direct", upstream, upstream, ""},
		{"direct", upstream + "/v1beta", upstream, ""},
		{"direct", upstream + "/v1", upstream, "v1"},
		{"direct", upstream + "/v1alpha", upstream, "v1alpha"},
		{"direct", upstream + "/proxy/v1/", upstream + "/proxy", "v1"},
		{"direct", upstream + "/v1/internal", upstream + "/v1/internal", ""},
		{"direct", "https://v1", "https://v1", ""},
	} {
		t.Run(tc.mode+"/"+tc.address, func(t *testing.T) {
			p := Profile{Agent: "gemini", Mode: tc.mode, Config: patch}
			result := deploy(t, p, map[string]*string{env: &old}, tc.address)
			want := "# preserve\nKEEP=yes\nEXTRA=yes\n"
			if tc.version != "" {
				want += "GOOGLE_GENAI_API_VERSION='" + tc.version + "'\n"
			}
			// The restore check expects these three lines last, in order.
			want += "GEMINI_API_KEY='" + credential + "'\nGOOGLE_GEMINI_BASE_URL='" + tc.base + "'\nGEMINI_MODEL='" + modelID + "'\n"
			if *result[env] != want {
				t.Fatal("unexpected Gemini API version, endpoint or unrelated file change")
			}
		})
	}

	custom := Profile{Agent: "gemini", Mode: "custom", Config: old}
	if *deploy(t, custom, nil, gateway)[env] != old {
		t.Fatal("custom Gemini file was rewritten")
	}
}
