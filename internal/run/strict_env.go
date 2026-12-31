package run

import (
	"os"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
)

func envPolicyOptions(cfg config.Config) reuse.EnvPolicyOptions {
	return reuse.EnvPolicyOptions{
		Allowlist:    cfg.Cache.EnvKeys,
		AllowlistSet: cfg.Cache.EnvKeysSet,
		StrictEnv:    cfg.Cache.StrictEnv,
	}
}

func effectiveTestBaseEnv(cfg config.Config, baseEnv []string) []string {
	if !cfg.Cache.StrictEnv {
		return baseEnv
	}
	return reuse.FilterStrictEnv(baseEnv, cfg.Cache.EnvKeys)
}

func (o Options) baseEnv() []string {
	if o.testEnv != nil {
		return o.testEnv
	}
	return os.Environ()
}
