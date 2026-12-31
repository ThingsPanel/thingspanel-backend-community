package service

import "project/internal/dal"

func cleanupPlatformTelemetry(cutoff int64) error {
	return dal.History.DeleteTelemetrDataByTime(cutoff)
}
