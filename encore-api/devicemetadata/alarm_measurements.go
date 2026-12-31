package devicemetadata

import "github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/directory"

type AutomationMeasurement struct {
	Key  string
	Name string
	Unit string
}

func alarmMeasurements(raw []byte) []AutomationMeasurement {
	items := directory.Measurements(raw)
	if items == nil {
		return nil
	}
	result := make([]AutomationMeasurement, len(items))
	for i, v := range items {
		result[i] = AutomationMeasurement(v)
	}
	return result
}
