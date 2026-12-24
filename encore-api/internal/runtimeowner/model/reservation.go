package model

import (
	"errors"
	"time"
)

var ErrDeviceIdentityState = errors.New("device identity reservation is missing or inconsistent")

type DeviceIDReservation struct {
	ID        string     `gorm:"column:id;primaryKey"`
	TenantID  string     `gorm:"column:tenant_id;not null"`
	State     string     `gorm:"column:state;not null;size:16"`
	CreatedAt time.Time  `gorm:"column:created_at;not null"`
	DeletedAt *time.Time `gorm:"column:deleted_at"`
}

func (DeviceIDReservation) TableName() string { return "device_id_reservations" }
