package scheduler

import "time"

// Section is the config section that holds one section per scheduler,
// keyed by the scheduler name: schedulers.jobs, schedulers.reports, ...
const Section = "schedulers"

// Config is the section of a scheduler. Each entry of Jobs overrides the
// job added in code under the same name; naming a job that was not added
// is an error.
type Config struct {
	// Location is the time zone of the schedules, e.g. "Asia/Ho_Chi_Minh".
	// Empty means UTC.
	Location string `koanf:"location"`
	// SingleReplica makes one replica at a time run the jobs, the one that holds
	// LockKey in Redis. By default every replica runs them.
	SingleReplica bool `koanf:"single_replica"`
	// RedisClient is the redb client that holds the lock, such as "cache".
	RedisClient string `koanf:"redis_client"`
	// LockKey is the key of the lock, such as "orders:scheduler:reports". Services
	// that share a Redis need different ones.
	LockKey string `koanf:"lock_key"`
	// Jobs overrides jobs by name.
	Jobs map[string]JobConfig `koanf:"jobs"`
}

// JobConfig overrides a job; empty fields keep the value set in code.
type JobConfig struct {
	// Schedule is a cron expression with five fields (minute hour
	// day-of-month month day-of-week) or a descriptor: @hourly, @daily,
	// @every 30s, ...
	Schedule string `koanf:"schedule"`
	// Timeout bounds each run; 0 keeps the code value.
	Timeout time.Duration `koanf:"timeout" validate:"gte=0"`
	// Overlap is what happens when a run is due while the previous one
	// still runs: allow, skip or replace.
	Overlap Overlap `koanf:"overlap" validate:"omitempty,oneof=allow skip replace"`
	// Enabled turns the job off when false.
	Enabled *bool `koanf:"enabled"`
}

// Overlap is the policy for a run that is due while the previous run of the
// same job is still running.
type Overlap string

// Overlap policies.
const (
	// OverlapSkip skips the new run (the default).
	OverlapSkip Overlap = "skip"
	// OverlapAllow runs both.
	OverlapAllow Overlap = "allow"
	// OverlapReplace cancels the running one and starts the new run.
	OverlapReplace Overlap = "replace"
)
