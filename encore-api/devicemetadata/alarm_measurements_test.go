package devicemetadata

import "testing"

func TestAlarmMeasurements(t *testing.T) {
	got := alarmMeasurements([]byte(`{"fields":[{"kind":"TELEMETRY","identifier":"level","name":{"default":"水位"},"unit":"m"},{"kind":"EVENT","identifier":"level"}]}`))
	if len(got) != 1 || got[0].Name != "水位" || got[0].Unit != "m" || got[0].Key != "level" || len(alarmMeasurements(nil)) != 0 {
		t.Fatal(got)
	}
}
