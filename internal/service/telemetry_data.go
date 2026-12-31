package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/deviceevidence"
	dal "project/internal/dal"
	model "project/internal/model"
	"project/pkg/errcode"

	"github.com/mintance/go-uniqid"
	"github.com/sirupsen/logrus"
	"github.com/xuri/excelize/v2"
)

type TelemetryData struct{}

func (*TelemetryData) GetCurrentTelemetrData(device_id string) (interface{}, error) {
	// d, err := dal.GetCurrentTelemetrData(device_id)
	// 数据源替换
	d, err := dal.GetCurrentTelemetryDataEvolution(device_id)
	if err != nil {
		return nil, err
	}

	// 查询设备信息
	deviceInfo, err := dal.GetDeviceByID(device_id)
	if err != nil {
		return nil, err
	}
	telemetryModelMap := make(map[string]*model.DeviceModelTelemetry)
	telemetryModelUintMap := make(map[string]interface{})
	telemetryModelRWMap := make(map[string]interface{})
	// 是否有设备配置
	if deviceInfo.DeviceConfigID != nil {
		// 查询设备配置
		deviceConfig, err := dal.GetDeviceConfigByID(*deviceInfo.DeviceConfigID)
		if err != nil {
			return nil, err
		}
		// 是否有设备模板
		if shouldLoadLegacyTelemetryMetadata(deviceConfig) {
			// 查询遥测模型
			telemetryModel, err := dal.GetDeviceModelTelemetryDataList(*deviceConfig.DeviceTemplateID)
			if err != nil {
				return nil, err
			}
			if len(telemetryModel) > 0 {
				// 遍历并转换为map
				for _, v := range telemetryModel {
					telemetryModelMap[v.DataIdentifier] = v
					telemetryModelUintMap[v.DataIdentifier] = v.Unit
					telemetryModelRWMap[v.DataIdentifier] = v.ReadWriteFlag
				}
			}
		}
	}
	// 格式化返回值
	data := make([]map[string]interface{}, 0)
	if len(d) > 0 {
		for _, v := range d {
			tmp := make(map[string]interface{})
			tmp["device_id"] = v.DeviceID
			tmp["key"] = v.Key
			tmp["ts"] = v.T
			tmp["tenant_id"] = v.TenantID
			if v.BoolV != nil {
				tmp["value"] = v.BoolV
			}
			if v.NumberV != nil {
				tmp["value"] = v.NumberV
			}
			if v.StringV != nil {
				tmp["value"] = v.StringV
			}
			// 是否有设备模型
			if len(telemetryModelMap) > 0 {
				telemetryModel, ok := telemetryModelMap[v.Key]
				if ok {
					tmp["label"] = telemetryModel.DataName
					tmp["unit"] = telemetryModelUintMap[v.Key]
					tmp["read_write_flag"] = telemetryModelRWMap[v.Key]
					tmp["data_type"] = telemetryModel.DataType
					if telemetryModel.DataType != nil && *telemetryModel.DataType == "Enum" {
						var enumItems []model.EnumItem
						json.Unmarshal([]byte(*telemetryModel.AdditionalInfo), &enumItems)
						tmp["enum"] = enumItems
					}
				}
			}
			data = append(data, tmp)
		}
	}

	return data, err
}

// 根据设备ID和key获取当前遥测数据
func (*TelemetryData) GetCurrentTelemetrDataKeys(req *model.GetTelemetryCurrentDataKeysReq) (interface{}, error) {
	// d, err := dal.GetCurrentTelemetrData(device_id)
	// 数据源替换
	d, err := dal.GetCurrentTelemetryDataEvolutionByKeys(req.DeviceID, req.Keys)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	// 查询设备信息
	deviceInfo, err := dal.GetDeviceByID(req.DeviceID)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	telemetryModelMap := make(map[string]*model.DeviceModelTelemetry)
	telemetryModelUintMap := make(map[string]interface{})
	// 是否有设备配置
	if deviceInfo.DeviceConfigID != nil {
		// 查询设备配置
		deviceConfig, err := dal.GetDeviceConfigByID(*deviceInfo.DeviceConfigID)
		if err != nil {
			return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
				"sql_error": err.Error(),
			})
		}
		// 是否有设备模板
		if shouldLoadLegacyTelemetryMetadata(deviceConfig) {
			// 查询遥测模型
			telemetryModel, err := dal.GetDeviceModelTelemetryDataList(*deviceConfig.DeviceTemplateID)
			if err != nil {
				return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
					"sql_error": err.Error(),
				})
			}
			if len(telemetryModel) > 0 {
				// 遍历并转换为map
				for _, v := range telemetryModel {
					telemetryModelMap[v.DataIdentifier] = v
					telemetryModelUintMap[v.DataIdentifier] = v.Unit
				}
			}
		}
	}
	// 格式化返回值
	data := make([]map[string]interface{}, 0)
	if len(d) > 0 {
		for _, v := range d {
			tmp := make(map[string]interface{})

			tmp["device_id"] = v.DeviceID
			tmp["key"] = v.Key
			tmp["ts"] = v.T
			tmp["tenant_id"] = v.TenantID
			if v.BoolV != nil {
				tmp["value"] = v.BoolV
			}
			if v.NumberV != nil {
				tmp["value"] = v.NumberV
			}
			if v.StringV != nil {
				tmp["value"] = v.StringV
			}
			// 是否有设备模型
			if len(telemetryModelMap) > 0 {
				telemetryModel, ok := telemetryModelMap[v.Key]
				if ok {
					tmp["label"] = telemetryModel.DataName
					tmp["unit"] = telemetryModelUintMap[v.Key]
					tmp["data_type"] = telemetryModel.DataType
					if telemetryModel.DataType != nil && *telemetryModel.DataType == "Enum" {
						var enumItems []model.EnumItem
						json.Unmarshal([]byte(*telemetryModel.AdditionalInfo), &enumItems)
						tmp["enum"] = enumItems
					}
				}
			}
			data = append(data, tmp)
		}
	}

	return data, err
}

func shouldLoadLegacyTelemetryMetadata(config *model.DeviceConfig) bool {
	return config != nil && config.DeviceTemplateID != nil && !hasNativeDeviceConfigBinding(config)
}

// 返回数据格式{"key":value,"key1":value1}
func (*TelemetryData) GetCurrentTelemetrDataForWs(device_id string) (interface{}, error) {
	// d, err := dal.GetCurrentTelemetrData(device_id)

	// 数据源替换
	d, err := dal.GetCurrentTelemetryDataEvolution(device_id)
	if err != nil {
		return nil, err
	}

	// 格式化返回值
	data := make(map[string]interface{})
	if len(d) > 0 {
		for _, v := range d {
			if v.BoolV != nil {
				data[v.Key] = v.BoolV
			}
			if v.NumberV != nil {
				data[v.Key] = v.NumberV
			}
			if v.StringV != nil {
				data[v.Key] = v.StringV
			}
		}
	}
	return data, err
}

// 返回数据格式{"key":value,"key1":value1}
func (*TelemetryData) GetCurrentTelemetrDataKeysForWs(device_id string, keys []string) (interface{}, error) {
	// d, err := dal.GetCurrentTelemetrData(device_id)

	// 数据源替换
	d, err := dal.GetCurrentTelemetryDataEvolutionByKeys(device_id, keys)
	if err != nil {
		return nil, err
	}

	// 格式化返回值
	data := make(map[string]interface{})
	if len(d) > 0 {
		for _, v := range d {
			if v.BoolV != nil {
				data[v.Key] = v.BoolV
			}
			if v.NumberV != nil {
				data[v.Key] = v.NumberV
			}
			if v.StringV != nil {
				data[v.Key] = v.StringV
			}
		}
	}
	return data, err
}

func (*TelemetryData) GetTelemetrHistoryData(req *model.GetTelemetryHistoryDataReq) (interface{}, error) {
	// 时间戳转换
	sT := req.StartTime * 1000
	eT := req.EndTime * 1000

	d, err := dal.History.GetHistoryTelemetrData(req.DeviceID, req.Key, sT, eT)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	// 格式化返回值
	data := make([]map[string]interface{}, 0)
	if len(d) > 0 {
		for _, v := range d {
			tmp := make(map[string]interface{})

			tmp["device_id"] = v.DeviceID
			tmp["key"] = v.Key
			tmp["ts"] = v.T
			tmp["tenant_id"] = v.TenantID
			if v.BoolV != nil {
				tmp["value"] = v.BoolV
			}
			if v.NumberV != nil {
				tmp["value"] = v.NumberV
			}
			if v.StringV != nil {
				tmp["value"] = v.StringV
			}
			data = append(data, tmp)
		}
	}

	return data, nil
}

func (*TelemetryData) DeleteTelemetrData(req *model.DeleteTelemetryDataReq) error {
	err := dal.History.DeleteTelemetrData(req.DeviceID, req.Key)
	if err != nil {
		return err
	}
	// 删除当前值
	err = dal.DeleteCurrentTelemetryData(req.DeviceID, req.Key)
	return err
}

func (*TelemetryData) GetCurrentTelemetrDetailData(device_id string) (interface{}, error) {
	data, err := dal.GetCurrentTelemetrDetailData(device_id)
	if err != nil {
		return nil, err
	}

	return deviceevidence.CurrentTelemetry((*deviceevidence.Telemetry)(data)), nil
}

func (*TelemetryData) GetTelemetrHistoryDataByPage(req *model.GetTelemetryHistoryDataByPageReq) (interface{}, error) {
	if *req.ExportExcel {
		var addr string
		f := excelize.NewFile()
		f.SetCellValue("Sheet1", "A1", "时间")
		f.SetCellValue("Sheet1", "B1", "数值")

		batchSize := 100000
		offset := 0
		rowNumber := 2

		for {
			datas, err := dal.History.GetHistoryTelemetrDataByExport(req, offset, batchSize)
			if err != nil {
				return addr, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
					"sql_error": err.Error(),
				})
			}
			if len(datas) == 0 {
				break
			}
			for _, data := range datas {
				t := time.Unix(0, data.T*int64(time.Millisecond))
				f.SetCellValue("Sheet1", fmt.Sprintf("A%d", rowNumber), t.Format("2006-01-02 15:04:05"))
				// 根据字段值类型判断并写入B列
				cellRef := fmt.Sprintf("B%d", rowNumber)

				if data.StringV != nil && *data.StringV != "" {
					// 如果字符串值不为空，写入字符串值
					f.SetCellValue("Sheet1", cellRef, *data.StringV)
				} else if data.NumberV != nil {
					// 如果数值不为空，写入数值
					f.SetCellValue("Sheet1", cellRef, *data.NumberV)
				} else if data.BoolV != nil {
					// 如果布尔值不为空，写入布尔值
					f.SetCellValue("Sheet1", cellRef, *data.BoolV)
				} else {
					// 如果所有值都为空，写入空字符串或其他默认值
					f.SetCellValue("Sheet1", cellRef, "")
				}
				rowNumber++
			}
			offset += batchSize
		}

		// 创建保存目录
		uploadDir := "./files/excel/"
		if err := os.MkdirAll(uploadDir, os.ModePerm); err != nil {
			return "", errcode.WithVars(errcode.CodeFilePathGenError, map[string]interface{}{
				"error": err.Error(),
			})
		}

		// 生成文件名
		uniqidStr := uniqid.New(uniqid.Params{
			Prefix:      "excel",
			MoreEntropy: true,
		})
		addr = "files/excel/数据列表" + uniqidStr + ".xlsx"

		// 保存文件
		if err := f.SaveAs(addr); err != nil {
			return "", errcode.WithVars(errcode.CodeFileSaveError, map[string]interface{}{
				"error": err.Error(),
			})
		}

		return addr, nil
	}

	//  暂时忽略总数
	_, data, err := dal.History.GetHistoryTelemetrDataByPage(req)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	// 格式化
	var easyData []map[string]interface{}
	for _, v := range data {
		d := make(map[string]interface{})
		d["ts"] = v.T
		d["key"] = v.Key
		if v.StringV != nil {
			d["value"] = v.StringV
		} else if v.NumberV != nil {
			d["value"] = v.NumberV
		} else if v.BoolV != nil {
			d["value"] = v.BoolV
		} else {
			d["value"] = ""
		}

		easyData = append(easyData, d)
	}
	return easyData, nil
}

func (*TelemetryData) GetTelemetrHistoryDataByPageV2(req *model.GetTelemetryHistoryDataByPageReq) (interface{}, error) {
	if req.ExportExcel != nil && *req.ExportExcel {
		var addr string
		f := excelize.NewFile()
		f.SetCellValue("Sheet1", "A1", "时间")
		f.SetCellValue("Sheet1", "B1", "数值")

		batchSize := 100000
		offset := 0
		rowNumber := 2

		for {
			datas, err := dal.History.GetHistoryTelemetrDataByExport(req, offset, batchSize)
			if err != nil {
				return addr, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
					"sql_error": err.Error(),
				})
			}
			if len(datas) == 0 {
				break
			}
			for _, data := range datas {
				t := time.Unix(0, data.T*int64(time.Millisecond))
				f.SetCellValue("Sheet1", fmt.Sprintf("A%d", rowNumber), t.Format("2006-01-02 15:04:05.000"))
				// 根据字段值类型判断并写入B列
				cellRef := fmt.Sprintf("B%d", rowNumber)

				if data.StringV != nil && *data.StringV != "" {
					// 如果字符串值不为空，写入字符串值
					f.SetCellValue("Sheet1", cellRef, *data.StringV)
				} else if data.NumberV != nil {
					// 如果数值不为空，写入数值
					f.SetCellValue("Sheet1", cellRef, *data.NumberV)
				} else if data.BoolV != nil {
					// 如果布尔值不为空，写入布尔值
					f.SetCellValue("Sheet1", cellRef, *data.BoolV)
				} else {
					// 如果所有值都为空，写入空字符串或其他默认值
					f.SetCellValue("Sheet1", cellRef, "")
				}
				rowNumber++
			}
			offset += batchSize
		}

		// 创建保存目录
		uploadDir := "./files/excel/"
		if err := os.MkdirAll(uploadDir, os.ModePerm); err != nil {
			return nil, errcode.WithVars(errcode.CodeFilePathGenError, map[string]interface{}{
				"error": err.Error(),
			})
		}

		// 生成文件名
		uniqidStr := uniqid.New(uniqid.Params{
			Prefix:      "excel",
			MoreEntropy: true,
		})
		fileName := "数据列表" + uniqidStr + ".xlsx"
		filePath := "files/excel/" + fileName

		// 保存文件
		if err := f.SaveAs(filePath); err != nil {
			return nil, errcode.WithVars(errcode.CodeFileSaveError, map[string]interface{}{
				"error": err.Error(),
			})
		}

		result := map[string]interface{}{
			"filePath":   filePath,
			"fileName":   fileName,
			"fileType":   "excel",
			"createTime": time.Now().Format("2006-01-02T15:04:05-0700"),
		}

		return result, nil
	}

	//  暂时忽略总数
	total, data, err := dal.History.GetHistoryTelemetrDataByPage(req)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	// 格式化
	var easyData []map[string]interface{}
	for _, v := range data {
		d := make(map[string]interface{})
		d["ts"] = v.T
		d["key"] = v.Key
		if v.StringV != nil {
			d["value"] = v.StringV
		} else if v.NumberV != nil {
			d["value"] = v.NumberV
		} else if v.BoolV != nil {
			d["value"] = v.BoolV
		} else {
			d["value"] = ""
		}

		easyData = append(easyData, d)
	}
	dataRsp := make(map[string]interface{})
	dataRsp["total"] = total
	dataRsp["list"] = easyData
	return dataRsp, nil
}

func (*TelemetryData) GetTelemetrSetLogsDataListByPage(req *model.GetTelemetrySetLogsListByPageReq) (interface{}, error) {
	count, data, err := dal.GetTelemetrySetLogsListByPage(req)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	dataMap := make(map[string]interface{})
	dataMap["count"] = count
	dataMap["list"] = data
	return dataMap, nil
}

/*
 1. 部分参数说明：
    aggregate_window [聚合间隔]
    - no_aggregate 不聚合
    - "30s","1m","2m","5m","10m","30m","1h","3h","6h","1d","7d","1mo"
    time_range
    - 时间范围，后端支持的参数有：custom，last_5m，last_15m，last_30m，last_1h，last_3h 当选择自定义时，后端会根据开始和结束时间来判断是否超过3小时，如过超过3小时，则不能选择"不聚合"
    aggregate_function [聚合方法]
    - avg 平均数
    - max 最大值
 2. 前端筛选联动规则：
    - 页面初始化：最近1小时 - 不聚合 - 默认不展示计算方式，当选择了间隔后 展示两种计算方式（平均值/最大值）
    - 最近5分钟 - 展示全部聚合间隔
    - 最近15分钟 - 展示全部聚合间隔
    - 最近30分钟 - 展示全部聚合间隔
    - 最近1小时 - 展示全部聚合间隔
    - 最近3小时 - 间隔默认选择"30秒"（不聚合不可选） - 计算方式默认为 "平均值"
    - 最近6小时 - 间隔默认选择"1分钟"（不聚合，小于等于30秒的不可选） - 计算方式默认为 "平均值"
    - 最近12小时 - 间隔默认选择"2分钟"（不聚合，小于等于1分钟的不可选） - 计算方式默认为 "平均值"
    - 最近24小时 - 间隔默认选择"5分钟"（不聚合，小于等于2分钟的不可选） - 计算方式默认为 "平均值"
    - 最近3天 - 间隔默认选择"10分钟"（不聚合，小于等于5分钟的不可选） - 计算方式默认为 "平均值"
    - 最近7天 - 间隔默认选择"30分钟"（不聚合，小于等于10分钟的不可选） - 计算方式默认为 "平均值"
    - 最近15天 - 间隔默认选择"1小时"（不聚合，小于等于30分钟的不可选） - 计算方式默认为 "平均值"
    - 最近30天 - 间隔默认选择"1小时"（不聚合，小于等于30分钟的不可选） - 计算方式默认为 "平均值"
    - 最近60天 - 间隔默认选择"3小时"（不聚合，小于等于1小时的不可选） - 计算方式默认为 "平均值"
    - 最近90天 - 间隔默认选择"6小时"（不聚合，小于等于3小时的不可选） - 计算方式默认为 "平均值"
    - 最近6个月 - 间隔默认选择"6小时"（不聚合，小于等于3小时的不可选） - 计算方式默认为 "平均值"
    - 最近1年 - 间隔默认选择"1个月"（不聚合，小于等于7天的不可选） - 计算方式默认为 "平均值"
    - 今天 - 间隔默认选择"5分钟"（不聚合，小于等于2分钟的不可选） - 计算方式默认为 "平均值"
    - 昨天 - 间隔默认选择"5分钟"（不聚合，小于等于2分钟的不可选） - 计算方式默认为 "平均值"
    - 前天 - 间隔默认选择"5分钟"（不聚合，小于等于2分钟的不可选） - 计算方式默认为 "平均值"
    - 上周今日 - 间隔默认选择"5分钟"（不聚合，小于等于2分钟的不可选） - 计算方式默认为 "平均值"
    - 本周 - 间隔默认选择"30分钟"（不聚合，小于等于10分钟的不可选） - 计算方式默认为 "平均值"
    - 上周 - 间隔默认选择"30分钟"（不聚合，小于等于10分钟的不可选） - 计算方式默认为 "平均值"
    - 本月 - 间隔默认选择"1小时"（不聚合，小于等于30分钟的不可选） - 计算方式默认为 "平均值"
    - 上个月 - 间隔默认选择"1小时"（不聚合，小于等于30分钟的不可选） - 计算方式默认为 "平均值"
    - 今年 - 间隔默认选择"1个月"（不聚合，小于等于7天的不可选） - 计算方式默认为 "平均值"
    - 去年 - 间隔默认选择"1个月"（不聚合，小于等于7天的不可选） - 计算方式默认为 "平均值"

请求参数示例，前端可以直接用这个开发：
```

	{
	    "device_id": "4a5b326c-ba99-9ea2-34a9-1c484d69a1ab",
	    "key": "temperature",
	    "start_time": 1691048558615446,
	    "end_time": 1691048693603021,
	    "aggregate_window": "no_aggregate",
	    "time_range": "custom"
	}

```
30秒最大值
```

	{
	    "device_id": "4a5b326c-ba99-9ea2-34a9-1c484d69a1ab",
	    "key": "temperature",
	    "start_time": 1691048558615446,
	    "end_time": 1691048693603021,
	    "aggregate_window": "30s",
	    "aggregate_function":"max"
	}

```
*/
func telemetryStatistics() deviceevidence.Statistics {
	return deviceevidence.Statistics{
		Raw:       dal.History.GetTelemetrStatisticData,
		Aggregate: dal.History.GetTelemetrStatisticaAgregationData,
		Windows:   dal.StatisticAggregateWindowMillisecond,
		Now:       time.Now,
		ExportDir: "./files/excel/telemetry/",
		Exported:  func(path string) { logrus.Info("CSV文件已创建:", path) },
		Failure:   func(code int) error { return errcode.New(code) },
		WithVars:  func(code int, vars map[string]any) error { return errcode.WithVars(code, vars) },
		Database: func(message string) error {
			return errcode.WithData(errcode.CodeDBError, map[string]any{"sql_error": message})
		},
	}
}

func (*TelemetryData) GetTelemetrServeStatisticData(req *model.GetTelemetryStatisticReq) (any, error) {
	return telemetryStatistics().Read((*deviceevidence.StatisticRequest)(req))
}

func processTimeRange(req *model.GetTelemetryStatisticReq) error {
	return telemetryStatistics().ResolveRange((*deviceevidence.StatisticRequest)(req))
}

// TelemetryPutMessage 处理遥测数据下发
// 参数:
//
//	ctx: 上下文
//	userID: 用户ID，用于记录操作日志
//	param: 下发的消息内容
//	operationType: 操作类型
//
// 返回:
//
//	error: 处理过程中的错误
func (t *TelemetryData) TelemetryPutMessage(ctx context.Context, userID string, param *model.PutMessage, operationType string) error {
	if param == nil || operationType != "1" {
		return errors.New("standard telemetry control requires an authenticated manual request")
	}
	_, err := submitStandardControl(ctx, userID, param.DeviceID, "telemetry", param.Value)
	return err
}

func (*TelemetryData) ServeMsgCountByTenantId(tenantId string) (int64, error) {
	cnt, err := dal.History.GetTelemetryDataCountByTenantId(tenantId)
	if err != nil {
		return 0, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	return cnt, err
}

// GetTelemetryStatisticDataByDeviceIds 根据设备ID和key查询遥测统计数据
func (*TelemetryData) GetTelemetryStatisticDataByDeviceIds(req *model.GetTelemetryStatisticByDeviceIdReq) (interface{}, error) {
	// 参数验证
	if len(req.DeviceIds) != len(req.Keys) {
		return nil, errcode.WithVars(errcode.CodeParamError, map[string]interface{}{
			"error":            "设备ID数量与key数量必须一致",
			"device_ids_count": len(req.DeviceIds),
			"keys_count":       len(req.Keys),
		})
	}

	if len(req.DeviceIds) == 0 {
		return nil, errcode.WithVars(errcode.CodeParamError, map[string]interface{}{
			"error": "设备ID和key不能为空",
		})
	}

	// 调用DAL层查询数据
	results, err := dal.History.GetTelemetryStatisticDataByDeviceIds(
		req.DeviceIds,
		req.Keys,
		req.TimeType,
		req.Limit,
		req.AggregateMethod,
	)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	// 直接返回ChartValue数组
	var chartData []model.ChartValue
	for _, result := range results {
		key, _ := result["key"].(string)

		if req.AggregateMethod == "count" {
			// 计数查询结果
			if count, exists := result["count"]; exists {
				if countVal, ok := count.(int64); ok {
					// 根据time_type生成相应的时间格式
					now := time.Now()
					var timeStr string
					switch req.TimeType {
					case "hour":
						timeStr = now.Format("2006-01-02 15:00:00") // 整点小时
					case "day":
						timeStr = now.Format("2006-01-02") // 只显示日期
					case "week":
						timeStr = now.Format("2006-01-02") // 周的开始日期
					case "month":
						timeStr = now.Format("2006-01") // 年-月
					case "year":
						timeStr = now.Format("2006") // 只显示年
					default:
						timeStr = now.Format("2006-01-02 15:04:05") // 默认格式
					}

					chartData = append(chartData, model.ChartValue{
						Key:   key,
						Time:  timeStr,
						Value: float64(countVal),
					})
				}
			}
		} else if req.AggregateMethod == "diff" {
			// 差值查询结果 - 时间窗口分组数据
			if data, exists := result["data"]; exists {
				if dataSlice, ok := data.([]map[string]interface{}); ok {
					for _, item := range dataSlice {
						var timeStr string
						var value float64

						// 处理时间
						if time_val, ok := item["time"].(string); ok {
							timeStr = time_val
						}

						// 处理数值
						if val, ok := item["value"].(float64); ok {
							value = val
						}

						chartData = append(chartData, model.ChartValue{
							Key:   key,
							Time:  timeStr,
							Value: value,
						})
					}
				}
			}
		} else if data, exists := result["data"]; exists {
			// 时间序列数据
			if dataSlice, ok := data.([]map[string]interface{}); ok {
				for _, item := range dataSlice {
					var timeStr string
					var value float64

					// 处理时间戳 - 根据time_type使用不同的格式
					if timestamp, ok := item["timestamp"].(int64); ok {
						t := time.Unix(0, timestamp*int64(time.Millisecond))
						switch req.TimeType {
						case "hour":
							// 小时级：保持整点小时，带时区
							hourTime := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, t.Location())
							timeStr = hourTime.Format("2006-01-02T15:04:05.000-07:00")
						case "day":
							// 天级：保持整天，带时区
							dayTime := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
							timeStr = dayTime.Format("2006-01-02T15:04:05.000-07:00")
						case "week":
							// 周级：保持周的开始日期，带时区
							weekTime := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
							timeStr = weekTime.Format("2006-01-02T15:04:05.000-07:00")
						case "month":
							// 月级：保持月的第一天，带时区
							monthTime := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
							timeStr = monthTime.Format("2006-01-02T15:04:05.000-07:00")
						case "year":
							// 年级：保持年的第一天，带时区
							yearTime := time.Date(t.Year(), 1, 1, 0, 0, 0, 0, t.Location())
							timeStr = yearTime.Format("2006-01-02T15:04:05.000-07:00")
						default:
							timeStr = t.Format("2006-01-02T15:04:05.000-07:00") // 默认格式，带时区
						}
					}

					// 处理数值
					if val, ok := item["value"].(float64); ok {
						value = val
					} else if val, ok := item["value"].(int64); ok {
						value = float64(val)
					}

					chartData = append(chartData, model.ChartValue{
						Key:   key,
						Time:  timeStr,
						Value: value,
					})
				}
			}
		}
	}

	return chartData, nil
}

// getDeviceConfigID 获取设备配置ID（辅助函数）
