package deviceRepo

import (
	"context"
	"time"

	"github.com/pipewave-dev/go-pkg/core/repository/impl-dynamodb/device/exprbuilder"
	"github.com/pipewave-dev/go-pkg/pkg/observer"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

const fnDeleteStale = "deviceRepo.DeleteStale"

// DeleteStale is a full table Scan and must only run from a scheduled sweep,
// never on a request path.
func (r *deviceRepo) DeleteStale(ctx context.Context, before time.Time) (deleted int, aErr aerror.AError) {
	var op observer.Operation
	ctx, op = r.obs.StartOperation(ctx, fnDeleteStale)
	defer op.Finish(aErr)

	deleter := exprbuilder.DeviceDeleter{
		ConfigStore: r.cfg,
	}
	deleted, aErr = deleter.DeleteStale(ctx, r.ddb, exprbuilder.DeleteStaleParams{
		Before: before,
	})
	return deleted, aErr
}
