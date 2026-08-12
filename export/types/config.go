package types

type EnvType struct {
	Info *InfoT `koanf:"INFO"`

	AutoMigration bool `koanf:"AUTO_MIGRATION"`

	ActiveConnection *ActiveConnectionT `koanf:"ACTIVE_CONNECTION"`
	PingChecker      *PingCheckerT      `koanf:"PING_CHECKER"`

	RateLimiter *RateLimiterT `koanf:"RATE_LIMITER"`

	AnonymousInstance *AnonymousInstanceT `koanf:"ANONYMOUS_INSTANCE"`

	WorkerPool *WorkerPoolT `koanf:"WORKER_POOL"`

	ExtractHeader *ExtractHeaderT `koanf:"EXTRACT_HEADER"`
	Cors          *CorsT          `koanf:"CORS"`

	Otel     *OtelT         `koanf:"OTEL"`
	Metrics  *MetricsT      `koanf:"METRICS"`
	Valkey   *ValkeyT       `koanf:"VALKEY"`
	DynamoDB *DynamoConfigT `koanf:"DYNAMODB"`

	Postgres *PostgresT `koanf:"POSTGRES"`

	Push *PushT `koanf:"PUSH"`
}

func (e *EnvType) Validate() {
	e.Info.validate()
	e.Cors.validate()
	e.ActiveConnection.validate()
	e.PingChecker.validate()
	e.RateLimiter.validate()
	e.AnonymousInstance.validate()
	e.Otel.validate()
	if e.Metrics != nil {
		e.Metrics.validate()
	}
	e.WorkerPool.validate()
	if e.Push != nil {
		e.Push.validate()
	}
}

func (e *EnvType) LoadDefault() {
	e.ensureNonNil()

	e.Info.loadDefault()
	e.ActiveConnection.loadDefault()
	e.PingChecker.loadDefault()
	e.RateLimiter.loadDefault()
	e.WorkerPool.loadDefault()
	e.Otel.loadDefault()
	if e.Metrics == nil {
		e.Metrics = &MetricsT{}
	}
	e.Metrics.loadDefault()
	e.DynamoDB.Tables.loadDefault()
	e.Push.loadDefault()
}

// ensureNonNil allocates zero-value sub-configs for any block missing from
// the loaded YAML/env config, so Validate()/LoadDefault() never dereference
// a nil pointer receiver.
func (e *EnvType) ensureNonNil() {
	if e.Info == nil {
		e.Info = &InfoT{}
	}
	if e.ActiveConnection == nil {
		e.ActiveConnection = &ActiveConnectionT{}
	}
	if e.PingChecker == nil {
		e.PingChecker = &PingCheckerT{}
	}
	if e.RateLimiter == nil {
		e.RateLimiter = &RateLimiterT{}
	}
	if e.AnonymousInstance == nil {
		e.AnonymousInstance = &AnonymousInstanceT{}
	}
	if e.WorkerPool == nil {
		e.WorkerPool = &WorkerPoolT{}
	}
	if e.ExtractHeader == nil {
		e.ExtractHeader = &ExtractHeaderT{}
	}
	if e.Cors == nil {
		e.Cors = &CorsT{}
	}
	if e.Otel == nil {
		e.Otel = &OtelT{}
	}
	if e.Valkey == nil {
		e.Valkey = &ValkeyT{}
	}
	if e.DynamoDB == nil {
		e.DynamoDB = &DynamoConfigT{}
	}
	if e.Postgres == nil {
		e.Postgres = &PostgresT{}
	}
	if e.Push == nil {
		e.Push = &PushT{}
	}
}
