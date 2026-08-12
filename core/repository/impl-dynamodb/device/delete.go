package deviceRepo

import (
	"context"

	"github.com/pipewave-dev/go-pkg/core/repository/impl-dynamodb/device/exprbuilder"
	"github.com/pipewave-dev/go-pkg/pkg/observer"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

const fnDelete = "deviceRepo.Delete"

func (r *deviceRepo) Delete(ctx context.Context, userID string, token string) (aErr aerror.AError) {
	var op observer.Operation
	ctx, op = r.obs.StartOperation(ctx, fnDelete)
	defer op.Finish(aErr)

	deleter := exprbuilder.DeviceDeleter{
		ConfigStore: r.cfg,
	}
	// Deleting a token that is already gone, or owned by a different user, is
	// not an error: reaping a dead token races with the client unregistering
	// it, and the exprbuilder layer treats a UserID condition mismatch as a
	// no-op success rather than an error.
	aErr = deleter.Delete(ctx, r.ddb.Client(), exprbuilder.DeleteParams{
		UserID: userID,
		Token:  token,
	})
	return aErr
}
