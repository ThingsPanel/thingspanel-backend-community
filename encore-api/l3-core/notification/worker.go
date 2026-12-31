package notification

import (
	"context"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification/delivery"
)

type WorkerStore = delivery.WorkerStore
type WorkerOptions = delivery.WorkerOptions
type WorkerCycle = delivery.WorkerCycle
type WorkerStats = delivery.WorkerStats
type Worker = delivery.Worker

var ErrWorkerInvalidConfig = delivery.ErrWorkerInvalidConfig
var ErrWorkerStarted = delivery.ErrWorkerStarted
var ErrWorkerStopped = delivery.ErrWorkerStopped
var ErrWorkerPersistResult = delivery.ErrWorkerPersistResult
var _ WorkerStore = (*Store)(nil)

func NewWorker(options WorkerOptions) (*Worker, error) {
	var background func(context.Context, chan struct{})
	if store, ok := options.Store.(*Store); ok {
		if sender, ok := options.Sender.(*InstancePluginSender); ok && sender.Client != nil {
			background = func(ctx context.Context, done chan struct{}) { store.smsLoop(ctx, sender.Client, done) }
		}
	}
	return delivery.NewWorker(options, background)
}
