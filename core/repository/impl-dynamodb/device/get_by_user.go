package deviceRepo

import (
	"context"

	"github.com/pipewave-dev/go-pkg/core/domain/entities"
	"github.com/pipewave-dev/go-pkg/core/repository/impl-dynamodb/device/exprbuilder"
	"github.com/pipewave-dev/go-pkg/pkg/observer"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

const fnGetByUser = "deviceRepo.GetByUser"

func (r *deviceRepo) GetByUser(ctx context.Context, userID string) (devices []entities.Device, aErr aerror.AError) {
	var op observer.Operation
	ctx, op = r.obs.StartOperation(ctx, fnGetByUser)
	defer op.Finish(aErr)

	querier := exprbuilder.DeviceQuerier{
		ConfigStore: r.cfg,
	}
	// A user with no devices yields an empty slice, not RecordNotFound.
	devices, aErr = querier.ByUser(ctx, r.ddb.Client(), exprbuilder.ByUserParams{
		UserID: userID,
	})
	if aErr != nil {
		return nil, aErr
	}

	return devices, nil
}
