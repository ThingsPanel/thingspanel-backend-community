package dal

import (
	"context"
	"fmt"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/deviceevidence"
	global "project/pkg/global"
)

type TelemetryDatasAggregate = deviceevidence.TelemetryDatasAggregate

func GetTelemetryDatasAggregate(_ context.Context, req TelemetryDatasAggregate) ([]map[string]interface{}, error) {
	return deviceevidence.ReadAggregate(global.DB, GetQueryString2, req)
}
func aggregateQueryArgs(req TelemetryDatasAggregate) []interface{} {
	return deviceevidence.AggregateQueryArgs(req)
}

// 获取queryString，支持差值计算
func GetQueryString2(_ string) string {
	queryString := fmt.Sprintf(
		`WITH FilteredData AS (
				SELECT
					ts / 1000 AS ts_sec,
					number_v
				FROM
					telemetry_datas
				WHERE
					ts BETWEEN ? AND ? AND key = ? AND device_id = ?
					AND number_v IS NOT NULL
					AND abs(number_v) < 1e15
			),
			TimeIntervals AS (
				SELECT
					ts_sec - (ts_sec %% ?) AS x,
					MAX(number_v) - MIN(number_v) AS y
				FROM
					FilteredData
				GROUP BY
					x
			)
			SELECT
				x * 1000 AS x,
				(x + ?) * 1000 AS x2,
				y
			FROM
				TimeIntervals
			WHERE
				y IS NOT NULL
			ORDER BY
				x ASC;`,
	)

	return queryString
}
