package deviceRepo

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pipewave-dev/go-pkg/core/repository"
	"github.com/pipewave-dev/go-pkg/pkg/observer"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
)

type deviceRepo struct {
	cfg  configprovider.ConfigStore
	pool *pgxpool.Pool
	obs  observer.Observability
}

func New(
	cfg configprovider.ConfigStore,
	pool *pgxpool.Pool,
	obs observer.Observability,
) repository.DeviceStore {
	ins := &deviceRepo{
		cfg:  cfg,
		pool: pool,
		obs:  obs,
	}
	return ins
}
