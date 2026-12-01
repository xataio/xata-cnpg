/*
Copyright © contributors to CloudNativePG, established as
CloudNativePG a Series of LF Projects, LLC.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cloudnative-pg/machinery/pkg/log"
	"k8s.io/utils/ptr"

	"github.com/xataio/xata-cnpg/pkg/management/postgres/constants"
	"github.com/xataio/xata-cnpg/pkg/postgres"
)

const (
	outputPluginLibrariesParameter = "output_plugin_libraries"
	describeConfigTimeout          = 10 * time.Second
	outputPluginsRetryInterval     = 10 * time.Minute
	outputPluginsCheckInterval     = time.Second
)

// configureOutputPlugins filters the requested setting after computing the shared hash.
// Instances on different minors must agree on the desired configuration hash.
func (instance *Instance) configureOutputPlugins(
	ctx context.Context, conf string, config *postgres.PgConfiguration,
) (string, error) {
	var key string
	for name := range config.GetConfigurationParameters() {
		// The renderer sorts the keys. The last assignment wins in PostgreSQL.
		if strings.EqualFold(name, outputPluginLibrariesParameter) && name > key {
			key = name
		}
	}

	if key == "" {
		instance.outputPluginsCheck.configure(nil, "")
		return conf, nil
	}
	if instance.supportsOutputPlugins == nil {
		supported, err := instance.probeOutputPluginSupport(ctx)
		if err != nil {
			// Don't silently drop an explicit, potentially more restrictive allowlist.
			return "", err
		}
		instance.supportsOutputPlugins = &supported
	}
	lines, filtered := splitOutputPlugins(conf)
	if *instance.supportsOutputPlugins {
		instance.outputPluginsCheck.configure(ptr.To(config.GetConfig(key)), lines)
		return conf, nil
	}
	instance.outputPluginsCheck.configure(nil, "")
	return filtered, nil
}

// splitOutputPlugins separates the parameter assignments from a rendered configuration.
func splitOutputPlugins(conf string) (assignments, other string) {
	var pluginLines, rest strings.Builder
	for line := range strings.Lines(conf) {
		key, _, found := strings.Cut(line, "=")
		if found && strings.EqualFold(strings.TrimSpace(key), outputPluginLibrariesParameter) {
			pluginLines.WriteString(line)
		} else {
			rest.WriteString(line)
		}
	}
	return pluginLines.String(), rest.String()
}

// RestoreOutputPlugins replaces only the assignments copied by pg_rewind with
// the locally compatible assignments from the configuration rendered before rewind.
func (instance *Instance) RestoreOutputPlugins(ctx context.Context) error {
	name := filepath.Join(instance.PgData, constants.PostgresqlCustomConfigurationFile)
	conf, err := os.ReadFile(name) // #nosec G304
	if err != nil {
		return err
	}
	lines, rest := splitOutputPlugins(string(conf))
	localLines := instance.outputPluginsCheck.localLines
	if lines == localLines {
		return nil
	}
	_, err = InstallPgDataFileContent(ctx, instance.PgData, localLines+rest, constants.PostgresqlCustomConfigurationFile)
	return err
}

// outputPluginsCheck is the state of the check of the running server.
type outputPluginsCheck struct {
	// wanted is nil when the local file must not set the parameter.
	wanted     *string
	localLines string
	agreed     bool
	// retryAfter is the end of the wait after a corrective reload
	retryAfter time.Time
}

func (check *outputPluginsCheck) configure(wanted *string, lines string) {
	if !ptr.Equal(check.wanted, wanted) {
		*check = outputPluginsCheck{wanted: wanted}
	}
	check.localLines = lines
}

// OutputPluginsNeedReload reports whether the GUC needs a corrective reload and
// how soon to check again. Even when unset, check once to catch a lost reload
// after removal, including after replacement of the instance manager.
func (instance *Instance) OutputPluginsNeedReload(ctx context.Context) (bool, time.Duration) {
	check := &instance.outputPluginsCheck
	if check.agreed || (instance.supportsOutputPlugins != nil && !*instance.supportsOutputPlugins) {
		return false, 0
	}
	db, err := instance.GetSuperUserDB()
	if err != nil {
		return false, outputPluginsCheckInterval
	}
	ctx, cancel := context.WithTimeout(ctx, describeConfigTimeout)
	defer cancel()
	return instance.outputPluginsNeedReload(ctx, db, time.Now())
}

// OutputPluginsReloadSent starts the wait before the next corrective reload.
// A server that cannot load the file must not get a reload on each reconciliation.
func (instance *Instance) OutputPluginsReloadSent() {
	instance.outputPluginsCheck.retryAfter = time.Now().Add(outputPluginsRetryInterval)
}

func (instance *Instance) outputPluginsNeedReload(
	ctx context.Context, db *sql.DB, now time.Time,
) (bool, time.Duration) {
	contextLogger := log.FromContext(ctx)
	check := &instance.outputPluginsCheck

	var setting, source, sourceFile string
	err := db.QueryRowContext(ctx,
		"SELECT setting, source, COALESCE(sourcefile, '') FROM pg_catalog.pg_settings WHERE name = $1",
		outputPluginLibrariesParameter).Scan(&setting, &source, &sourceFile)
	if errors.Is(err, sql.ErrNoRows) && check.wanted == nil {
		check.agreed = true
		return false, 0
	}
	if err != nil {
		contextLogger.Warning("Cannot read output_plugin_libraries from the server, will retry", "err", err.Error())
		return false, outputPluginsCheckInterval
	}

	fromCustomConf := sourceFile == filepath.Join(instance.PgData, constants.PostgresqlCustomConfigurationFile)
	// Honor higher precedence settings outside custom.conf. If PostgreSQL is
	// using its default, a configured value must still be loaded from the file.
	stale := fromCustomConf && (check.wanted == nil || setting != *check.wanted) ||
		source == "default" && check.wanted != nil
	if !stale {
		check.agreed = true
		check.retryAfter = time.Time{}
		return false, 0
	}
	if now.Before(check.retryAfter) {
		return false, check.retryAfter.Sub(now)
	}
	contextLogger.Info("Live output plugin setting is stale", "setting", setting, "source", source)
	return true, outputPluginsCheckInterval
}

// probeOutputPluginSupport asks the postgres executable, because the server is
// not running when the configuration is first written.
func (instance *Instance) probeOutputPluginSupport(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, describeConfigTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, GetPostgresExecutableName(), "--describe-config") // #nosec
	cmd.Env = instance.buildPostgresEnv()
	out, err := cmd.Output()
	return parseOutputPluginSupport(out, err)
}

func parseOutputPluginSupport(out []byte, runErr error) (bool, error) {
	// PostgresOrphansReaper can collect the exit status first. A complete row
	// still proves support. Its absence proves nothing, so that case is an error.
	if runErr != nil && !errors.Is(runErr, syscall.ECHILD) {
		return false, fmt.Errorf("describing the postgres configuration: %w", runErr)
	}
	row := []byte(outputPluginLibrariesParameter + "\t")
	for line := range bytes.Lines(out) {
		if bytes.HasPrefix(line, row) && bytes.HasSuffix(line, []byte("\n")) {
			return true, nil
		}
	}
	if runErr != nil {
		return false, fmt.Errorf("describing the postgres configuration: %w", runErr)
	}
	return false, nil
}
