// Command tp-mqtt-worker consumes reliable broker ingress without opening an HTTP listener.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"project/initialize"
	"project/internal/app"
	"project/internal/automationbridge"
	"project/internal/query"
	"project/pkg/global"

	gormadapter "github.com/casbin/gorm-adapter/v3"
	"github.com/redis/go-redis/v9"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	path := flag.String("config", "", "explicit worker configuration file")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, *path); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func validate(v *viper.Viper) error {
	if v.GetString("mqtt.input_profile") != "ingress_v1" || !v.GetBool("uplink.enable") {
		return errors.New("worker requires mqtt.input_profile=ingress_v1 and uplink.enable=true")
	}
	for _, key := range []string{"broker", "broker_cell", "broker_instance", "client_id", "user", "pass"} {
		if strings.TrimSpace(v.GetString("mqtt."+key)) == "" {
			return fmt.Errorf("worker requires mqtt.%s", key)
		}
	}
	// This worker depends on durable, independent sessions. An offline
	// member of a shared group can still be selected by the broker.
	if v.GetBool("mqtt.enable_shared_subscription") {
		return errors.New("worker requires independent MQTT subscriptions")
	}
	if !v.GetBool("mqtt.target_scoped_publisher") {
		return errors.New("worker requires mqtt.target_scoped_publisher=true")
	}
	if driver := v.GetString("relational.driver"); driver != "" && driver != "postgres" {
		return errors.New("worker requires PostgreSQL")
	}
	return nil
}

func cache(ctx context.Context, raw string) (*redis.Client, error) {
	opts, err := redis.ParseURL(raw)
	if err != nil {
		return nil, errors.New("invalid worker Redis URL")
	}
	client := redis.NewClient(opts)
	if client.Ping(ctx).Err() != nil {
		client.Close()
		return nil, errors.New("worker Redis unavailable")
	}
	return client, nil
}

func run(ctx context.Context, path string) error {
	if path == "" {
		return errors.New("worker requires -config")
	}
	v, err := app.LoadConfigFile(path)
	if err != nil {
		return errors.New("cannot load worker configuration")
	}
	a := &app.Application{Logger: logrus.New(), ServiceManager: app.NewServiceManager()}
	if err := app.WithConfig(v)(a); err != nil {
		return err
	}
	if err := validate(viper.GetViper()); err != nil {
		return err
	}
	if err := automationbridge.Initialize(); err != nil || !automationbridge.NativeEnabled() {
		return errors.New("worker requires native automation configuration")
	}
	dsn := os.Getenv("TP_MQTT_WORKER_DATABASE_URL")
	if strings.TrimSpace(dsn) == "" {
		return errors.New("worker requires TP_MQTT_WORKER_DATABASE_URL")
	}
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return errors.New("invalid worker database configuration")
	}
	pool, err := db.DB()
	if err != nil {
		return errors.New("cannot open worker database pool")
	}
	defer pool.Close()
	var versions []int
	// Schema installation belongs exclusively to the migration command.
	if db.WithContext(startup).Raw("SELECT version_number FROM sys_version LIMIT 2").Scan(&versions).Error != nil || len(versions) != 1 || versions[0] != global.VERSION_NUMBER {
		return errors.New("worker requires a migrated platform database matching this build")
	}
	a.DB = db
	global.DB = db
	query.SetDefault(db)
	gormadapter.TurnOffAutoMigrate(db)
	if initialize.CasbinInit() != nil {
		return errors.New("worker authorization initialization failed")
	}
	primary, err := cache(startup, os.Getenv("TP_MQTT_WORKER_REDIS_URL"))
	if err != nil {
		return err
	}
	defer primary.Close()
	a.RedisClient = primary
	global.REDIS = primary
	global.STATUS_REDIS = primary
	global.TPSSEManager = global.NewSSEManager()
	if raw := os.Getenv("TP_DEVICE_STATUS_REDIS_URL"); raw != "" {
		status, err := cache(startup, raw)
		if err != nil {
			return err
		}
		defer status.Close()
		global.STATUS_REDIS = status
	}
	cancel()
	// NewApplication also registers a scheduler. Keep this process scoped to transport.
	for _, option := range []app.Option{app.WithNorthboundSource(), app.WithStorageService(), app.WithFlowService(), app.WithMQTTService(), app.WithDownlinkService()} {
		if err := option(a); err != nil {
			return fmt.Errorf("worker configuration: %w", err)
		}
	}
	if err := a.StartContext(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer a.ServiceManager.StopAll()
	logrus.Info("MQTT worker started")
	<-ctx.Done()
	return nil
}
