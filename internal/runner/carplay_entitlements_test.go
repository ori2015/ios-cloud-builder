package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const audioVideoPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>com.apple.developer.carplay-audio</key><true/>
<key>com.apple.developer.carplay-video</key><false/>
<key>com.apple.developer.carplay-maps</key><string>yes</string>
<key>com.apple.developer.carplay-INVALID</key><true/>
<key>aps-environment</key><string>production</string>
</dict></plist>`

func TestDeclaredCarPlayKeysOnlyTrueAndWellFormed(t *testing.T) {
	got := declaredCarPlayKeys([]byte(audioVideoPlist))
	if want := []string{"com.apple.developer.carplay-audio"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("declared = %v, want %v", got, want)
	}
	if !requestsAssociatedDomains([]byte(audioVideoPlist)) {
		t.Fatal("a CarPlay declaration must be recorded as a request")
	}
	if declaredCarPlayKeys([]byte("not a plist")) != nil {
		t.Fatal("garbage must declare nothing")
	}
}

func TestNarrowCarPlayRemovesUndeclaredOnly(t *testing.T) {
	profile := map[string]any{
		"com.apple.developer.carplay-audio": true,
		"com.apple.developer.carplay-video": true,
		"application-identifier":            "TEAM.com.example.app",
	}
	out, dropped := narrowCarPlayEntitlements(profile, []string{"com.apple.developer.carplay-video"})
	if _, ok := out["com.apple.developer.carplay-audio"]; ok {
		t.Fatal("undeclared audio must be removed")
	}
	if out["com.apple.developer.carplay-video"] != true || out["application-identifier"] != "TEAM.com.example.app" {
		t.Fatalf("declared and non-CarPlay keys must stay: %v", out)
	}
	if !reflect.DeepEqual(dropped, []string{"com.apple.developer.carplay-audio"}) {
		t.Fatalf("dropped = %v", dropped)
	}
	if len(profile) != 3 {
		t.Fatal("the profile map must not be modified")
	}
}

func TestNarrowCarPlayNeverAdds(t *testing.T) {
	profile := map[string]any{"com.apple.developer.carplay-audio": true}
	out, _ := narrowCarPlayEntitlements(profile, []string{"com.apple.developer.carplay-maps"})
	if _, ok := out["com.apple.developer.carplay-maps"]; ok {
		t.Fatal("a key the profile does not grant must never be added")
	}
	if _, ok := out["com.apple.developer.carplay-audio"]; ok {
		t.Fatal("undeclared audio must be removed")
	}
}

func TestNarrowCarPlayWithoutDeclarationKeepsProfile(t *testing.T) {
	profile := map[string]any{"com.apple.developer.carplay-audio": true, "com.apple.developer.carplay-video": true}
	out, dropped := narrowCarPlayEntitlements(profile, nil)
	if !reflect.DeepEqual(out, profile) || dropped != nil {
		t.Fatal("no declaration must keep the profile's CarPlay entitlements (existing behaviour)")
	}
}

func TestValidateCarPlayKeys(t *testing.T) {
	if err := validateCarPlayKeys([]string{"com.apple.developer.carplay-audio", "com.apple.developer.carplay-video"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{
		{"com.apple.developer.associated-domains"},
		{"com.apple.developer.carplay-audio", "com.apple.developer.carplay-audio"},
		{"com.apple.developer.carplay-Audio"},
	} {
		if validateCarPlayKeys(bad) == nil {
			t.Fatalf("%v must be rejected", bad)
		}
	}
}

func TestTakeEntitlementsRequestCarriesCarPlay(t *testing.T) {
	app := t.TempDir()
	if err := os.WriteFile(filepath.Join(app, entitlementsRequestFile), []byte(audioVideoPlist), 0600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	req := takeEntitlementsRequest(app, &log)
	if !reflect.DeepEqual(req.CarPlay, []string{"com.apple.developer.carplay-audio"}) {
		t.Fatalf("CarPlay = %v", req.CarPlay)
	}
	if _, err := os.Stat(filepath.Join(app, entitlementsRequestFile)); !os.IsNotExist(err) {
		t.Fatal("the request file must always be removed")
	}
}
