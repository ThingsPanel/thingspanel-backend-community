package algorithm

import (
	"math"
	sdk "project/pkg/algorithmsdk"
)

type Algorithm = sdk.Algorithm

func Catalog() []Algorithm                                   { return sdk.Catalog() }
func Evaluate(id string, samples []float64) (float64, error) { return sdk.Evaluate(id, samples) }

func init() {
	for _, entry := range []struct {
		id, name, description string
		fn                    sdk.Calculator
	}{
		{"moving-average", "移动平均", "计算最近一个窗口的平均值，平滑数据波动。", average},
		{"trend", "趋势预测", "按采样顺序拟合直线，预测下一个采样值。", forecast},
		{"anomaly", "异常检测", "最新值偏离此前样本均值超过三倍总体标准差时输出 1，否则输出 0。", anomaly},
		{"predictive-maintenance", "预测性维护", "结合设备运行数据评估维护需求。", nil},
	} {
		if err := sdk.Register(Algorithm{ID: entry.id, Name: entry.name, Description: entry.description, Version: "1.0.0", Enterprise: entry.fn == nil}, entry.fn); err != nil {
			panic(err)
		}
	}
}

func average(xs []float64) (float64, error) {
	var mean float64
	for i, x := range xs {
		mean += (x - mean) / float64(i+1)
	}
	return mean, nil
}
func forecast(xs []float64) (float64, error) {
	mean, _ := average(xs)
	center := float64(len(xs)-1) / 2
	var numerator, denominator float64
	for i, x := range xs {
		dx := float64(i) - center
		numerator += dx * (x - mean)
		denominator += dx * dx
	}
	return mean + (center+1)*numerator/denominator, nil
}
func anomaly(xs []float64) (float64, error) {
	baseline := xs[:len(xs)-1]
	mean, _ := average(baseline)
	var norm float64
	for _, x := range baseline {
		norm = math.Hypot(norm, x-mean)
	}
	if math.Abs(xs[len(baseline)]-mean) > 3*(norm/math.Sqrt(float64(len(baseline)))) {
		return 1, nil
	}
	return 0, nil
}
