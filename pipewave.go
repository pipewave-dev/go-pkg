package pipewave

import (
	"log/slog"

	"github.com/pipewave-dev/go-pkg/core/delivery"
	"github.com/pipewave-dev/go-pkg/core/service/push/fcm"
	"github.com/pipewave-dev/go-pkg/export/adapters"
	"github.com/pipewave-dev/go-pkg/export/types"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
	"github.com/samber/do/v2"
)

type (
	ConfigStore    = configprovider.ConfigStore
	ModuleDelivery = delivery.ModuleDelivery

	PipewaveConfig struct {
		SlogIns *slog.Logger
		/* You can use the one of functions
		- ConfigFromYAML
		- ConfigFromStruct
		*/
		ConfigStore ConfigStore
		/* You can use the provided by the package.
		- `github.com/pipewave-dev/go-pkg/export/adapters/repo/dynamodb`
		- `github.com/pipewave-dev/go-pkg/export/adapters/repo/postgresql`
		*/
		RepositoryFactory adapters.RepositoryAdapter
		/* You can use the provided by the package.
		- `github.com/pipewave-dev/go-pkg/export/adapters/queue/valkey`
		*/
		QueueFactory adapters.QueueAdapter
		/* You can use the provided by the package.
		- `github.com/pipewave-dev/go-pkg/export/adapters/pubsub/valkey`
		*/
		PubsubFactory adapters.PubsubAdapter
	}
)

func New(config PipewaveConfig) ModuleDelivery {
	if config.SlogIns == nil {
		config.SlogIns = slog.Default()
	}
	if config.RepositoryFactory == nil || config.QueueFactory == nil || config.PubsubFactory == nil {
		panic("RepositoryFactory, QueueFactory, and PubsubFactory must be provided")
	}

	x := do.New(injectionPackage(
		config.ConfigStore,
		config.SlogIns,
		config.RepositoryFactory,
		config.QueueFactory,
		config.PubsubFactory,
	))
	m := do.MustInvoke[delivery.ModuleDelivery](x)
	return &module{ModuleDelivery: m, injector: x, cfg: config.ConfigStore}
}

// module decorates the core ModuleDelivery with access to the injector that
// built it, so the container can eagerly resolve optional singletons at
// startup. Only VerifyPushEnabled needs this today; the injector is
// deliberately NOT exported, so callers cannot reach arbitrary internals.
type module struct {
	delivery.ModuleDelivery
	injector do.Injector
	cfg      ConfigStore
}

// VerifyPushEnabled reports a misconfigured push setup when PUSH.ENABLED is
// true, and nil when push is disabled or builds successfully.
//
// This exists because push is resolved through an OPTIONAL do.Invoke in the
// mediator, which discards the error on purpose — a missing sender is exactly
// how "push is disabled" is represented there. That makes an enabled but
// unbuildable push indistinguishable from a disabled one: the container would
// boot healthy and never send a single notification. Config validation cannot
// catch it either, since it only checks the credential path is non-empty,
// never that it loads.
//
// The container calls this right after New and exits on error, so a
// deployment that asked for push and cannot have it fails loudly at startup.
func (m *module) VerifyPushEnabled() error {
	return fcm.VerifyPushEnabled(m.injector, m.cfg)
}

func ConfigFromYAML(yamlFiles []string) ConfigStore {
	return configprovider.FromYaml(
		yamlFiles,
	)
}

func ConfigFromStruct(configStruct types.EnvType) ConfigStore {
	return configprovider.FromGoStruct(
		configStruct,
	)
}
