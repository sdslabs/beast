package cr

import "testing"

func TestCheckBuildStream(t *testing.T) {
	const progress = `{"stream":"building"}`
	for _, data := range []string{"", progress + `{"error":"failed"}`, progress + `{"errorDetail":{"message":"failed"}}`, progress + `{"stream":`} {
		if err := checkBuildStream([]byte(data)); err == nil {
			t.Errorf("accepted failed or incomplete build: %s", data)
		}
	}
	if err := checkBuildStream([]byte(progress + "\n" + `{"aux":{"ID":"sha256:123"}}`)); err != nil {
		t.Fatal(err)
	}
}
