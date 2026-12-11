package spec_test

import (
	"encoding/json"
	"encoding/xml"
	"os"
	"os/exec"
	"strings"
	"testing"

	"umbasa.net/seraph/subsonic/spec"
)

// setServerVersion pins spec.ServerVersion for the duration of a test and
// restores it afterwards, so assertions do not depend on a hardcoded value.
func setServerVersion(t *testing.T, v string) {
	t.Helper()
	old := spec.ServerVersion
	spec.ServerVersion = v
	t.Cleanup(func() { spec.ServerVersion = old })
}

// envelopeJSON asserts the shared envelope fields on an already-unmarshalled
// "subsonic-response" object, as shown in the contract's Envelope example:
// status, version 1.16.1, type seraph, serverVersion, openSubsonic true.
func assertEnvelopeJSON(t *testing.T, envelope map[string]any, wantStatus string) map[string]any {
	t.Helper()

	if envelope == nil {
		t.Fatal("subsonic-response object missing or null")
	}
	if got := envelope["status"]; got != wantStatus {
		t.Errorf("status = %v, want %q", got, wantStatus)
	}
	if got := envelope["version"]; got != "1.16.1" {
		t.Errorf("version = %v, want %q", got, "1.16.1")
	}
	if got := envelope["type"]; got != "seraph" {
		t.Errorf("type = %v, want %q", got, "seraph")
	}
	if got := envelope["serverVersion"]; got != spec.ServerVersion {
		t.Errorf("serverVersion = %v, want %q (ServerVersion variable)", got, spec.ServerVersion)
	}
	if got := envelope["openSubsonic"]; got != true {
		t.Errorf("openSubsonic = %v, want true", got)
	}
	// xmlns is json:"-" and must not appear in JSON output.
	if _, ok := envelope["xmlns"]; ok {
		t.Errorf("JSON envelope must not contain xmlns, got %v", envelope["xmlns"])
	}
	return envelope
}

func marshalJSONResponse(t *testing.T, r *spec.Response) map[string]any {
	t.Helper()
	data, err := json.Marshal(spec.SubsonicResponse{Response: *r})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var doc struct {
		SubsonicResponse map[string]any `json:"subsonic-response"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("json.Unmarshal: %v (data: %s)", err, data)
	}
	return doc.SubsonicResponse
}

func marshalXMLResponse(t *testing.T, r *spec.Response) string {
	t.Helper()
	// Marshalling *Response directly yields the <subsonic-response> root; the
	// SubsonicResponse wrapper is the JSON envelope only (its xml field tag
	// would nest a second element).
	data, err := xml.Marshal(r)
	if err != nil {
		t.Fatalf("xml.Marshal: %v", err)
	}
	return string(data)
}

func TestNewResponseEncoding(t *testing.T) {
	setServerVersion(t, "1.2.3-test")

	wantServerVersion := spec.ServerVersion

	// JSON: matches the contract's Envelope example.
	jsonEnv := marshalJSONResponse(t, spec.NewResponse())
	assertEnvelopeJSON(t, jsonEnv, "ok")

	// XML: same attributes, plus the Subsonic xmlns namespace.
	xmlDoc := marshalXMLResponse(t, spec.NewResponse())

	for _, want := range []string{
		`<subsonic-response`,
		`status="ok"`,
		`version="1.16.1"`,
		`xmlns="http://subsonic.org/restapi"`,
		`type="seraph"`,
		`serverVersion="1.2.3-test"`,
		`openSubsonic="true"`,
	} {
		if !strings.Contains(xmlDoc, want) {
			t.Errorf("XML envelope missing %s, got: %s", want, xmlDoc)
		}
	}
	if wantServerVersion != "1.2.3-test" {
		t.Fatalf("test setup error: ServerVersion = %q", wantServerVersion)
	}

	// XML output must be well-formed and round-trip the envelope attributes.
	var decoded spec.Response
	if err := xml.Unmarshal([]byte(xmlDoc), &decoded); err != nil {
		t.Fatalf("xml.Unmarshal of marshalled envelope: %v", err)
	}
	if decoded.Status != "ok" || decoded.Version != "1.16.1" || decoded.Type != "seraph" {
		t.Errorf("decoded envelope mismatch: %+v", decoded)
	}
	if decoded.XMLNS != "http://subsonic.org/restapi" {
		t.Errorf("decoded xmlns = %q", decoded.XMLNS)
	}
	if decoded.ServerVersion != wantServerVersion {
		t.Errorf("decoded serverVersion = %q, want %q", decoded.ServerVersion, wantServerVersion)
	}
	if !decoded.OpenSubsonic {
		t.Error("decoded openSubsonic = false, want true")
	}
	if decoded.XMLName.Local != "subsonic-response" {
		t.Errorf("decoded root element = %q, want subsonic-response", decoded.XMLName.Local)
	}
}

func TestErrorEnvelopeEncoding(t *testing.T) {
	setServerVersion(t, "1.2.3-test")

	// Error code 10: required parameter is missing.
	r := spec.NewError(10, "required parameter %q is missing", "u")

	// JSON: {"subsonic-response": {..., "status": "failed",
	// "error": {"code": 10, "message": "..."}}}.
	jsonEnv := assertEnvelopeJSON(t, marshalJSONResponse(t, r), "failed")
	errObj, ok := jsonEnv["error"].(map[string]any)
	if !ok {
		t.Fatalf("error object missing or wrong type in JSON envelope: %v", jsonEnv["error"])
	}
	if got := errObj["code"]; got != float64(10) {
		t.Errorf("error.code = %v (%T), want 10", got, got)
	}
	if got := errObj["message"]; got != `required parameter "u" is missing` {
		t.Errorf("error.message = %v", got)
	}

	// XML: <error code="10" message="..."/> inside <subsonic-response status="failed">.
	xmlDoc := marshalXMLResponse(t, r)
	if !strings.Contains(xmlDoc, `status="failed"`) {
		t.Errorf("XML envelope missing status=\"failed\", got: %s", xmlDoc)
	}
	if !strings.Contains(xmlDoc, `<error code="10"`) {
		t.Errorf("XML envelope missing <error code=\"10\" .../>, got: %s", xmlDoc)
	}
	if !strings.Contains(xmlDoc, `message="required parameter &#34;u&#34; is missing"`) &&
		!strings.Contains(xmlDoc, `message="required parameter "u" is missing"`) {
		t.Errorf("XML envelope missing error message attribute, got: %s", xmlDoc)
	}

	// Round-trip: unmarshal into the package's own type and compare.
	var decoded spec.Response
	if err := xml.Unmarshal([]byte(xmlDoc), &decoded); err != nil {
		t.Fatalf("xml.Unmarshal of marshalled error envelope: %v", err)
	}
	if decoded.XMLName.Local != "subsonic-response" {
		t.Errorf("decoded root element = %q, want subsonic-response", decoded.XMLName.Local)
	}
	if decoded.Status != "failed" {
		t.Errorf("decoded status = %q, want failed", decoded.Status)
	}
	if decoded.Error == nil {
		t.Fatal("decoded error missing")
	}
	if decoded.Error.Code != 10 {
		t.Errorf("decoded error.code = %d, want 10", decoded.Error.Code)
	}
	if want := `required parameter "u" is missing`; decoded.Error.Message != want {
		t.Errorf("decoded error.message = %q, want %q", decoded.Error.Message, want)
	}
}

func TestErrorEnvelopeZeroCode(t *testing.T) {
	setServerVersion(t, "1.2.3-test")

	r := spec.NewError(0, "%s is not supported by Seraph", "getPodcasts")

	jsonEnv := assertEnvelopeJSON(t, marshalJSONResponse(t, r), "failed")
	errObj, ok := jsonEnv["error"].(map[string]any)
	if !ok {
		t.Fatalf("error object missing or wrong type in JSON envelope: %v", jsonEnv["error"])
	}
	if got := errObj["code"]; got != float64(0) {
		t.Errorf("error.code = %v, want 0", got)
	}
	if got := errObj["message"]; got != "getPodcasts is not supported by Seraph" {
		t.Errorf("error.message = %v", got)
	}

	xmlDoc := marshalXMLResponse(t, r)
	if !strings.Contains(xmlDoc, `status="failed"`) ||
		!strings.Contains(xmlDoc, `<error code="0"`) ||
		!strings.Contains(xmlDoc, `getPodcasts is not supported by Seraph`) {
		t.Errorf("XML error envelope unexpected, got: %s", xmlDoc)
	}
}

// TestServerVersionDefault: a build without ldflags advertises the dev
// default, not a version it does not have.
func TestServerVersionDefault(t *testing.T) {
	if os.Getenv("SPEC_LDFLAGS_PROBE") != "" {
		t.Skip("run by TestServerVersionFromLdflags")
	}
	if spec.ServerVersion != "0.0.0-dev" {
		t.Errorf("ServerVersion = %q, want the dev default", spec.ServerVersion)
	}
}

// TestServerVersionFromLdflags: the release build injects the version with
// -ldflags -X; the variable must be settable that way.
func TestServerVersionFromLdflags(t *testing.T) {
	if os.Getenv("SPEC_LDFLAGS_PROBE") != "" {
		if spec.ServerVersion != "9.9.9-probe" {
			t.Fatalf("ServerVersion = %q, want the injected value", spec.ServerVersion)
		}
		return
	}
	cmd := exec.Command("go", "test", "-count=1", "-run", "^TestServerVersionFromLdflags$",
		"-ldflags", "-X umbasa.net/seraph/subsonic/spec.ServerVersion=9.9.9-probe", ".")
	cmd.Env = append(os.Environ(), "SPEC_LDFLAGS_PROBE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("probe failed: %v\n%s", err, out)
	}
}

func TestUnsetPlayedIsOmitted(t *testing.T) {
	for _, v := range []any{&spec.TrackChild{}, &spec.Album{}} {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "played") {
			t.Errorf("JSON has played: %s", data)
		}
		data, err = xml.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "played") {
			t.Errorf("XML has played: %s", data)
		}
	}
}
