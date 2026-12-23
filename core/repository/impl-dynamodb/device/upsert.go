package deviceRepo

import (
	"context"
	"time"

	"github.com/pipewave-dev/go-pkg/core/domain/entities"
	"github.com/pipewave-dev/go-pkg/core/repository/impl-dynamodb/device/exprbuilder"
	"github.com/pipewave-dev/go-pkg/pkg/observer"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

const fnUpsert = "deviceRepo.Upsert"

func (r *deviceRepo) Upsert(ctx context.Context, device entities.Device) (aErr aerror.AError) {
	var op observer.Operation
	ctx, op = r.obs.StartOperation(ctx, fnUpsert)
	defer op.Finish(aErr)

	creator := exprbuilder.DeviceCreator{
		ConfigStore: r.cfg,
	}
	// The caller's CreatedAt/LastSeenAt are ignored: registration recency is
	// the server's fact, not the client's, and LastSeenAt drives the stale
	// sweep — a client that reported an old-but-nonzero value could keep a
	// dead token alive or get a live one reaped.
	aErr = creator.Upsert(ctx, r.ddb.Client(), exprbuilder.UpsertParams{
		Token:    device.Token,
		UserID:   device.UserID,
		Platform: device.Platform,
		Now:      time.Now(),
	})
	return aErr
}
