package devicemetadata

import "encoding/json"

type AutomationMeasurement struct {
	Key  string
	Name string
	Unit string
}

func alarmMeasurements(raw []byte) []AutomationMeasurement {
	var doc struct {
		Fields []struct {
			Kind, Identifier, Unit string
			Name                   struct{ Default string }
		}
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var result []AutomationMeasurement
	for _, f := range doc.Fields {
		if f.Kind == "TELEMETRY" {
			result = append(result, AutomationMeasurement{f.Identifier, f.Name.Default, f.Unit})
		}
	}
	return result
}
