package dal

import (
	"context"
	"encoding/json"
	"fmt"
	deviceevidence "github.com/ThingsPanel/thingspanel-common-components/pkg/deviceevidence"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ThingsPanel/thingspanel-backend-community/pkg/relational"

	model "project/internal/model"
	query "project/internal/query"
	global "project/pkg/global"

	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"gorm.io/gen/field"
	"gorm.io/gorm"

	tptodb "project/third_party/grpc/tptodb_client"
	pb "project/third_party/grpc/tptodb_client/grpc_tptodb"
)

func CreateTelemetrData(data *model.TelemetryData) error {
	return query.TelemetryData.Create(data)
}

func GetCurrentTelemetrData(deviceId string) ([]model.TelemetryData, error) {
	var re []model.TelemetryData
	sql := `
	SELECT *
	FROM (
		SELECT
			*,
			ROW_NUMBER() OVER (PARTITION BY key ORDER BY ts DESC) as rn
		FROM telemetry_datas
		WHERE device_id = ?
	) subquery
	WHERE rn = 1
	`
	r := global.DB.Raw(sql, deviceId).Scan(&re)
	if r.Error != nil {
		return nil, r.Error
	}

	return re, nil
}

// 根据设备ID，按ts倒序查找一条数据
func GetCurrentTelemetrDetailData(deviceId string) (*model.TelemetryData, error) {
	dbType := viper.GetString("grpc.tptodb_type")
	if dbType == "TSDB" || dbType == "KINGBASE" || dbType == "POLARDB" {
		var data []model.TelemetryData
		// 获取当前设备的第一条数据
		request := &pb.GetDeviceAttributesCurrentsRequest{
			DeviceId: deviceId,
		}
		request.Attribute = append(request.Attribute, "")
		r, err := tptodb.TptodbClient.GetDeviceAttributesCurrents(context.Background(), request)
		if err != nil {
			logrus.Printf("err: %+v", err)
			return nil, err
		}
		logrus.Printf("data: %+v", r.Data)
		err = json.Unmarshal([]byte(r.Data), &data)
		if err != nil {
			logrus.Printf("err: %+v", err)
			return nil, err
		}
		if len(data) > 0 {
			return &data[0], err
		}
		return &model.TelemetryData{}, err
	}

	re, err := query.TelemetryData.
		Where(query.TelemetryData.DeviceID.Eq(deviceId)).
		Order(query.TelemetryData.T.Desc()).
		First()
	if err != nil {
		logrus.Error(err)
		return re, err
	}
	return re, nil
}

func GetHistoryTelemetrData(deviceId, key string, startTime, endTime int64) ([]*model.TelemetryData, error) {
	dbType := viper.GetString("grpc.tptodb_type")
	if dbType == "TSDB" || dbType == "KINGBASE" || dbType == "POLARDB" {
		data := make([]*model.TelemetryData, 0)
		request := &pb.GetDeviceHistoryRequest{
			DeviceId:  deviceId,
			StartTime: startTime,
			EndTime:   endTime,
			Key:       key,
		}
		r, err := tptodb.TptodbClient.GetDeviceHistory(context.Background(), request)
		if err != nil {
			logrus.Printf("err: %+v", err)
			return nil, err
		}
		logrus.Printf("data: %+v", r.Data)
		err = json.Unmarshal([]byte(r.Data), &data)
		if err != nil {
			logrus.Printf("Unmarshal err:%v", err)
			return nil, err
		}

		return data, nil
	}

	data, err := query.TelemetryData.
		Where(query.TelemetryData.DeviceID.Eq(deviceId)).
		Where(query.TelemetryData.Key.Eq(key)).
		Where(query.TelemetryData.T.Between(startTime, endTime)).Find()
	if err != nil {
		return nil, err
	}
	return data, nil
}

func GetHistoryTelemetrDataByPage(p *model.GetTelemetryHistoryDataByPageReq) (int64, []*model.TelemetryData, error) {
	dbType := viper.GetString("grpc.tptodb_type")
	if dbType == "TSDB" || dbType == "KINGBASE" || dbType == "POLARDB" {
		data := make([]*model.TelemetryData, 0)
		request := &pb.GetDeviceHistoryWithPageAndPageRequest{
			DeviceId:  p.DeviceID,
			StartTime: p.StartTime,
			EndTime:   p.EndTime,
		}
		if len(p.Key) > 0 {
			request.Key = p.Key
		}
		r, err := tptodb.TptodbClient.GetDeviceHistoryWithPageAndPage(context.Background(), request)
		if err != nil {
			logrus.Printf("err: %+v", err)
			return 0, nil, err
		}

		logrus.Printf("data: %+v", r.Data)
		err = json.Unmarshal([]byte(r.Data), &data)
		if err != nil {
			logrus.Printf("err: %+v", err)
			return 0, nil, err
		}
		return int64(len(data)), data, nil
	}

	var count int64
	q := query.TelemetryData
	queryBuilder := q.WithContext(context.Background())

	queryBuilder = queryBuilder.Where(q.DeviceID.Eq(p.DeviceID))
	queryBuilder = queryBuilder.Where(q.Key.Eq(p.Key))

	// st := time.Unix(p.StartTime, 0)
	// et := time.Unix(p.EndTime, 0)

	queryBuilder = queryBuilder.Where(q.T.Between(p.StartTime, p.EndTime))

	count, err := queryBuilder.Count()
	if err != nil {
		logrus.Error(err)
		return count, nil, err
	}

	if p.Page != nil && p.PageSize != nil {
		queryBuilder = queryBuilder.Limit(*p.PageSize)
		queryBuilder = queryBuilder.Offset((*p.Page - 1) * *p.PageSize)
	}

	list, err := queryBuilder.Select().Order(q.T.Desc()).Find()
	if err != nil {
		logrus.Error(err)
		return count, list, err
	}

	return count, list, nil
}

func GetHistoryTelemetrDataByExport(p *model.GetTelemetryHistoryDataByPageReq, offset, batchSize int) ([]*model.TelemetryData, error) {
	q := query.TelemetryData
	queryBuilder := q.WithContext(context.Background())
	queryBuilder = queryBuilder.Where(q.DeviceID.Eq(p.DeviceID))
	queryBuilder = queryBuilder.Where(q.Key.Eq(p.Key))
	queryBuilder = queryBuilder.Where(q.T.Between(p.StartTime, p.EndTime))
	list, err := queryBuilder.Select().Offset(offset).Limit(batchSize).Order(q.T.Desc()).Find()
	if err != nil {
		logrus.Error(err)
		return list, err
	}

	return list, nil
}

// 批量插入
func CreateTelemetrDataBatch(data []*model.TelemetryData) error {
	// 先尝试直接批量插入
	err := query.TelemetryData.CreateInBatches(data, len(data))
	if err == nil {
		return nil // 成功插入，直接返回
	}
	// 检查是否为唯一约束冲突
	if !isUniqueConstraintError(err) {
		return err // 其他错误直接返回
	}
	// 发生冲突时，使用带冲突处理的SQL
	logrus.Debugf("发生(device_id,key,timestamp)唯一约束冲突，使用冲突处理SQL: data: %+v, err: %+v", data, err)
	db := global.DB
	if db == nil {
		return fmt.Errorf("telemetry database is not initialized")
	}
	keyColumn := "key"
	if db.Dialector.Name() == "mysql" {
		keyColumn = "`key`"
	}
	sql := `INSERT INTO telemetry_datas (device_id, ` + keyColumn + `, ts, number_v, string_v, bool_v, tenant_id) VALUES `

	values := make([]interface{}, 0, len(data)*7)
	placeholders := make([]string, 0, len(data))

	for i, d := range data {
		if db.Dialector.Name() == "mysql" {
			placeholders = append(placeholders, "(?,?,?,?,?,?,?)")
		} else {
			placeholders = append(placeholders, fmt.Sprintf("($%d, $%d, $%d, $%d, $%d, $%d, $%d)",
				i*7+1, i*7+2, i*7+3, i*7+4, i*7+5, i*7+6, i*7+7))
		}

		values = append(values, d.DeviceID, d.Key, d.T, d.NumberV, d.StringV, d.BoolV, d.TenantID)
	}

	sql += strings.Join(placeholders, ", ")
	if db.Dialector.Name() == "mysql" {
		sql += ` ON DUPLICATE KEY UPDATE
			number_v = VALUES(number_v),
			string_v = VALUES(string_v),
			bool_v = VALUES(bool_v)`
	} else {
		// 由于约束是(device_id, key, ts)，冲突时ts必然相等，直接更新。
		sql += ` ON CONFLICT (device_id, key, ts) DO UPDATE SET
		number_v = EXCLUDED.number_v,
		string_v = EXCLUDED.string_v,
		bool_v = EXCLUDED.bool_v`
	}

	return db.Exec(sql, values...).Error
}

// 检查是否为唯一约束冲突错误
func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	return relational.Classify(err) == relational.KindUnique
}

// 批量更新，如果没有则新增
func UpdateTelemetrDataBatch(data []*model.TelemetryData) error {
	// 条件字段，device_id, key
	for _, d := range data {
		var dc model.TelemetryCurrentData
		dc.DeviceID = d.DeviceID
		dc.Key = d.Key
		dc.NumberV = d.NumberV
		dc.StringV = d.StringV
		dc.BoolV = d.BoolV
		// 时间戳转time.Time
		dc.T = time.Unix(0, d.T*int64(time.Millisecond)).UTC()
		dc.TenantID = d.TenantID
		info, err := query.TelemetryCurrentData.
			Where(query.TelemetryCurrentData.DeviceID.Eq(d.DeviceID)).
			Where(query.TelemetryCurrentData.Key.Eq(d.Key)).
			Updates(map[string]interface{}{"number_v": d.NumberV, "string_v": d.StringV, "bool_v": d.BoolV, "ts": dc.T})
		if err != nil {
			return err
		} else if info.RowsAffected == 0 {
			err := query.TelemetryCurrentData.Create(&dc)
			if err != nil {
				logrus.Error(err)
				return err
			}
		}
	}
	return nil
}

// 删除数据
func DeleteTelemetrData(deviceId, key string) error {
	_, err := query.TelemetryData.
		Where(query.TelemetryData.DeviceID.Eq(deviceId)).
		Where(query.TelemetryData.Key.Eq(key)).
		Delete()
	return err
}

// 根据时间批量删除遥测数据
func DeleteTelemetrDataByTime(t int64) error {
	_, err := query.TelemetryData.Where(query.TelemetryData.T.Lte(t)).Delete()
	if err != nil {
		logrus.Error(err)
		return err
	} else {
		if err := vacuumTelemetryData(global.DB); err != nil {
			logrus.Warnf("Error during VACUUM FULL: %v", err)
		}
		return err
	}
}

func vacuumTelemetryData(db *gorm.DB) error {
	if db == nil || db.Dialector.Name() != "postgres" {
		return nil
	}
	return db.Exec("VACUUM FULL telemetry_datas").Error
}

// 非聚合查询(req.DeviceID, req.Key, req.StartTime, req.EndTime)
func GetTelemetrStatisticData(deviceID, key string, startTime, endTime int64) ([]map[string]interface{}, error) {
	dbType := viper.GetString("grpc.tptodb_type")
	if dbType == "TSDB" || dbType == "KINGBASE" || dbType == "POLARDB" {
		var fields []map[string]interface{}
		request := &pb.GetDeviceKVDataWithNoAggregateRequest{
			DeviceId:  deviceID,
			Key:       key,
			StartTime: startTime,
			EndTime:   endTime,
		}
		r, err := tptodb.TptodbClient.GetDeviceKVDataWithNoAggregate(context.Background(), request)
		if err != nil {
			logrus.Printf("err: %+v\n", err)
			return fields, err
		}
		logrus.Printf("data: %+v", r.Data)
		err = json.Unmarshal([]byte(r.Data), &fields)
		if err != nil {
			logrus.Printf("err: %+v\n", err)
			return nil, err
		}
		return fields, nil
	}

	q := query.TelemetryData
	queryBuilder := q.WithContext(context.Background())
	queryBuilder = queryBuilder.Where(q.DeviceID.Eq(deviceID))
	queryBuilder = queryBuilder.Where(q.Key.Eq(key))
	queryBuilder = queryBuilder.Where(q.T.Between(startTime, endTime))
	var data []map[string]interface{}
	err := queryBuilder.Select(q.T.As("x"), q.NumberV.As("y")).Scan(&data)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func GetTelemetrStatisticaAgregationData(deviceId, key string, sTime, eTime, aggregateWindow int64, aggregateFunc string) ([]map[string]interface{}, error) {
	var data []map[string]interface{}
	dbType := viper.GetString("grpc.tptodb_type")
	if dbType == "TSDB" || dbType == "KINGBASE" || dbType == "POLARDB" {
		request := &pb.GetDeviceKVDataWithAggregateRequest{
			DeviceId:        deviceId,
			Key:             key,
			StartTime:       sTime,
			EndTime:         eTime,
			AggregateWindow: aggregateWindow,
			AggregateFunc:   aggregateFunc,
		}
		r, err := tptodb.TptodbClient.GetDeviceKVDataWithAggregate(context.Background(), request)
		if err != nil {
			logrus.Printf("err: %+v\n", err)
			return nil, err
		}
		logrus.Printf("data: %+v", r.Data)
		err = json.Unmarshal([]byte(r.Data), &data)
		if err != nil {
			logrus.Printf("err: %+v\n", err)
			return nil, err
		}
		return data, nil
	}

	// pg数据库进行聚合查询
	telemetryDatasAggregate := TelemetryDatasAggregate{
		DeviceID:          deviceId,
		Key:               key,
		STime:             sTime,
		ETime:             eTime,
		AggregateWindow:   aggregateWindow,
		AggregateFunction: aggregateFunc,
	}

	data, err := GetTelemetryDatasAggregate(context.Background(), telemetryDatasAggregate)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func GetTelemetryDataCountByTenantId(tenantId string) (int64, error) {
	var count int64
	var explainOutput string

	sql := `
		EXPLAIN select * from telemetry_datas where tenant_id = ?;
		`
	err := global.DB.Raw(sql, tenantId).Row().Scan(&explainOutput)
	if err != nil {
		return count, err
	}
	re := regexp.MustCompile(`rows=(\d+)`)
	match := re.FindStringSubmatch(explainOutput)
	if len(match) > 1 {
		count, err = strconv.ParseInt(match[1], 10, 64)
		if err != nil {
			return 0, err
		}
	}
	return count, nil
}

// 支持的间隔之间
var StatisticAggregateWindowMicrosecond = map[string]int64{
	"30s": int64(time.Second * 30 / time.Microsecond),
	"1m":  int64(time.Minute / time.Microsecond),
	"2m":  int64(time.Minute * 2 / time.Microsecond),
	"5m":  int64(time.Minute * 5 / time.Microsecond),
	"10m": int64(time.Minute * 10 / time.Microsecond),
	"30m": int64(time.Minute * 30 / time.Microsecond),
	"1h":  int64(time.Hour / time.Microsecond),
	"3h":  int64(time.Hour * 3 / time.Microsecond),
	"6h":  int64(time.Hour * 6 / time.Microsecond),
	"1d":  int64(time.Hour * 24 / time.Microsecond),
	"7d":  int64(time.Hour * 24 * 7 / time.Microsecond),
	"1mo": int64(time.Hour * 24 * 30 / time.Microsecond),
}

var StatisticAggregateWindowMillisecond = map[string]int64{
	"30s": int64(time.Second * 30 / time.Millisecond),
	"1m":  int64(time.Minute / time.Millisecond),
	"2m":  int64(time.Minute * 2 / time.Millisecond),
	"5m":  int64(time.Minute * 5 / time.Millisecond),
	"10m": int64(time.Minute * 10 / time.Millisecond),
	"30m": int64(time.Minute * 30 / time.Millisecond),
	"1h":  int64(time.Hour / time.Millisecond),
	"3h":  int64(time.Hour * 3 / time.Millisecond),
	"6h":  int64(time.Hour * 6 / time.Millisecond),
	"1d":  int64(time.Hour * 24 / time.Millisecond),
	"7d":  int64(time.Hour * 24 * 7 / time.Millisecond),
	"1mo": int64(time.Hour * 24 * 30 / time.Millisecond),
}

// 根据设备id删除所有数据
func DeleteTelemetrDataByDeviceId(deviceId string, tx *query.QueryTx) error {
	_, err := tx.TelemetryData.Where(query.TelemetryData.DeviceID.Eq(deviceId)).Delete()
	return err
}

// GetTelemetryStatisticDataByDeviceIds 根据多个设备ID和key查询遥测统计数据
func GetTelemetryStatisticDataByDeviceIds(deviceIds []string, keys []string, timeType string, limit *int, aggregateMethod string) ([]map[string]interface{}, error) {
	return (deviceevidence.Series{DB: global.DB, Count: getDataCount, Difference: getDiffValueInTimeWindow, Log: logrus.Error}).Statistics(deviceIds, keys, timeType, limit, aggregateMethod)
}

// getDataCount 获取数据计数
func getDataCount(deviceId, key string, startTime, endTime int64) (int64, error) {
	q := query.TelemetryData
	queryBuilder := q.WithContext(context.Background())
	queryBuilder = queryBuilder.Where(q.DeviceID.Eq(deviceId))
	queryBuilder = queryBuilder.Where(q.Key.Eq(key))
	queryBuilder = queryBuilder.Where(q.T.Between(startTime, endTime))

	count, err := queryBuilder.Count()
	if err != nil {
		return 0, err
	}
	return count, nil
}

// getDataRange 获取数据范围
func getDataRange(deviceId, key string, startTime, endTime int64, limit *int) ([]map[string]interface{}, error) {
	q := query.TelemetryData
	queryBuilder := q.WithContext(context.Background())
	queryBuilder = queryBuilder.Where(q.DeviceID.Eq(deviceId))
	queryBuilder = queryBuilder.Where(q.Key.Eq(key))
	queryBuilder = queryBuilder.Where(q.T.Between(startTime, endTime))
	queryBuilder = queryBuilder.Order(q.T.Desc())

	if limit != nil {
		queryBuilder = queryBuilder.Limit(*limit)
	}

	var data []map[string]interface{}
	err := queryBuilder.Select(q.T.As("timestamp"), q.NumberV.As("value")).Scan(&data)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// getAggregatedData 获取聚合数据
func getAggregatedData(deviceId, key string, startTime, endTime int64, aggregateMethod string, limit *int) (interface{}, error) {
	q := query.TelemetryData
	queryBuilder := q.WithContext(context.Background())
	queryBuilder = queryBuilder.Where(q.DeviceID.Eq(deviceId))
	queryBuilder = queryBuilder.Where(q.Key.Eq(key))
	queryBuilder = queryBuilder.Where(q.T.Between(startTime, endTime))

	var result []map[string]interface{}
	var err error

	switch aggregateMethod {
	case "avg":
		err = queryBuilder.Select(q.NumberV.Avg().As("value")).Scan(&result)
	case "sum":
		err = queryBuilder.Select(q.NumberV.Sum().As("value")).Scan(&result)
	case "max":
		err = queryBuilder.Select(q.NumberV.Max().As("value")).Scan(&result)
	case "min":
		err = queryBuilder.Select(q.NumberV.Min().As("value")).Scan(&result)
	default:
		return nil, fmt.Errorf("不支持的聚合方式: %s", aggregateMethod)
	}

	if err != nil {
		return nil, err
	}

	// 返回聚合结果的第一条记录的value值
	if len(result) > 0 && result[0]["value"] != nil {
		return result[0]["value"], nil
	}

	return 0, nil
}

// getDiffValueInTimeWindow 获取指定时间窗口内的差值
func getDiffValueInTimeWindow(deviceId, key string, startTime, endTime int64) (*float64, error) {
	q := query.TelemetryData
	// gorm gen builders are mutable: reusing one for both queries makes the second
	// inherit the first's ORDER BY, so "oldest" returned the newest row and every
	// difference was 0. Each edge gets its own builder.
	edge := func(order field.Expr) ([]map[string]interface{}, error) {
		var rows []map[string]interface{}
		err := q.WithContext(context.Background()).
			Where(q.DeviceID.Eq(deviceId), q.Key.Eq(key), q.T.Between(startTime, endTime)).
			Select(q.NumberV.As("number_v"), q.StringV.As("string_v")).Order(order).Limit(1).Scan(&rows)
		return rows, err
	}

	// 查询最新的值 - 获取number_v和string_v字段
	latestData, err := edge(q.T.Desc())
	if err != nil {
		return nil, err
	}

	// 查询最旧的值 - 获取number_v和string_v字段
	oldestData, err := edge(q.T.Asc())
	if err != nil {
		return nil, err
	}

	// 如果没有数据
	if len(latestData) == 0 || len(oldestData) == 0 {
		return nil, nil
	}

	// 获取最新值
	latestValue, err := extractNumericValue(latestData[0])
	if err != nil {
		logrus.Error("提取最新数值失败:", err)
		return nil, nil
	}

	// 获取最旧值
	oldestValue, err := extractNumericValue(oldestData[0])
	if err != nil {
		logrus.Error("提取最旧数值失败:", err)
		return nil, nil
	}

	diff := latestValue - oldestValue
	return &diff, nil
}

// extractNumericValue 从数据记录中提取数值
func extractNumericValue(data map[string]interface{}) (float64, error) {
	return deviceevidence.NumericValue(data)
}
