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
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	postgresClient "github.com/cloudnative-pg/cnpg-i/pkg/postgres"
	"k8s.io/utils/ptr"

	apiv1 "github.com/xataio/xata-cnpg/api/v1"
	"github.com/xataio/xata-cnpg/pkg/management/postgres/constants"
)

const (
	describeWithGUC    = "output_plugin_libraries\tsuperuser\n"
	describeWithoutGUC = "wal_level\tpostmaster\n"
	pluginList         = "pgoutput, test_decoding, wal2json"
	pluginLine         = "Output_Plugin_Libraries = '" + pluginList + "'\n"
	customConfPath     = "/pgdata/custom.conf"
	fileSource         = "configuration file"
)

func TestParseOutputPluginSupport(t *testing.T) {
	tests := []struct {
		out     string
		err     error
		want    bool
		wantErr bool
	}{
		{out: describeWithGUC, want: true},
		{out: describeWithoutGUC},
		{out: "other\tsee output_plugin_libraries\n"},
		{out: "output_plugin_libraries_x\tsuperuser\n"},
		{out: describeWithGUC, err: syscall.ECHILD, want: true},
		{out: "output_plugin_libraries\tsuper", err: syscall.ECHILD, wantErr: true},
		{out: describeWithoutGUC, err: syscall.ECHILD, wantErr: true},
		{out: describeWithGUC, err: errors.New("exit status 1"), wantErr: true},
	}
	for _, tc := range tests {
		got, err := parseOutputPluginSupport([]byte(tc.out), tc.err)
		if got != tc.want || (err != nil) != tc.wantErr {
			t.Errorf("parse %q with %v: got %v, %v", tc.out, tc.err, got, err)
		}
	}
}

func refreshOutputPluginTestConfig(t *testing.T, instance *Instance, params map[string]string) (string, error) {
	t.Helper()
	cluster := &apiv1.Cluster{}
	cluster.Name = "test"
	cluster.Spec.PostgresConfiguration.Parameters = params
	if _, err := instance.RefreshConfigurationFilesFromCluster(
		t.Context(), cluster, false, postgresClient.OperationType_TYPE_RECONCILE,
	); err != nil {
		return "", err
	}
	conf, err := os.ReadFile(filepath.Join(instance.PgData, constants.PostgresqlCustomConfigurationFile))
	return string(conf), err
}

func newOutputPluginTestInstance(t *testing.T) *Instance {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "PG_VERSION"), []byte("18\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Instance{PgData: dir}
}

func TestRefreshOutputPlugins(t *testing.T) {
	params := map[string]string{"Output_Plugin_Libraries": pluginList}
	bin := filepath.Join(t.TempDir(), "postgres")
	t.Setenv("POSTGRES_NAME", bin)
	newInstance := newOutputPluginTestInstance(t)
	unset, err := refreshOutputPluginTestConfig(t, newInstance, nil)
	if err != nil || strings.Contains(unset, outputPluginLibrariesParameter) {
		t.Fatalf("unset must not write the GUC or run the nonexistent probe: %v\n%s", err, unset)
	}
	if _, err := refreshOutputPluginTestConfig(t, newInstance, params); err == nil {
		t.Fatal("a failed probe silently dropped the configured allowlist")
	}
	writeProbe := func(output string) {
		t.Helper()
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '"+output+"'\n"), 0o700); err != nil { //nolint:gosec
			t.Fatal(err)
		}
	}
	writeProbe(describeWithGUC)
	newConf, err := refreshOutputPluginTestConfig(t, newInstance, params)
	if err != nil || !strings.Contains(newConf, pluginLine) {
		t.Fatalf("expected explicit mixed-case setting: %v\n%s", err, newConf)
	}
	writeProbe(describeWithoutGUC)
	oldInstance := newOutputPluginTestInstance(t)
	oldConf, err := refreshOutputPluginTestConfig(t, oldInstance, params)
	if err != nil || strings.Contains(oldConf, pluginLine) || newInstance.ConfigSha256 != oldInstance.ConfigSha256 {
		t.Fatalf("expected only the local assignment to differ: %v\n%s", err, oldConf)
	}

	// Both directions: copied configuration may or may not contain the assignment.
	const other = "# another setting\nmax_connections = '200'\n"
	for _, tc := range []struct {
		instance   *Instance
		file, want string
	}{
		{oldInstance, other + pluginLine, other},
		{newInstance, other, pluginLine + other},
	} {
		file := filepath.Join(tc.instance.PgData, constants.PostgresqlCustomConfigurationFile)
		if err := os.WriteFile(file, []byte(tc.file), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := tc.instance.RestoreOutputPlugins(t.Context()); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(file) //nolint:gosec
		if err != nil || string(got) != tc.want {
			t.Fatalf("rewind got %q, %v; want %q", got, err, tc.want)
		}
	}
	newInstance.outputPluginsCheck.agreed = true
	if _, err := refreshOutputPluginTestConfig(t, newInstance, nil); err != nil || newInstance.outputPluginsCheck.agreed {
		t.Fatalf("removing the setting must restart verification: %v", err)
	}
}

func TestOutputPluginsReload(t *testing.T) {
	tests := map[string]struct {
		wanted     *string
		setting    string
		source     string
		file       string
		cooldown   time.Duration
		wantReload bool
		wantWait   time.Duration
	}{
		"unconfigured": {source: "default"},
		"applied":      {wanted: ptr.To(pluginList), setting: pluginList, source: fileSource, file: customConfPath},
		"loaded empty": {wanted: ptr.To(""), source: fileSource, file: customConfPath},
		"ALTER SYSTEM": {
			wanted: ptr.To(pluginList), setting: "pgoutput", source: fileSource, file: "/pgdata/postgresql.auto.conf",
		},
		"not loaded": {
			wanted: ptr.To(pluginList), source: "default", wantReload: true, wantWait: outputPluginsCheckInterval,
		},
		"removed": {
			setting: pluginList, source: fileSource, file: customConfPath,
			wantReload: true, wantWait: outputPluginsCheckInterval,
		},
		"cooldown": {wanted: ptr.To(pluginList), source: "default", cooldown: time.Minute, wantWait: time.Minute},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close() //nolint:errcheck
			mock.ExpectQuery("pg_settings").WillReturnRows(
				sqlmock.NewRows([]string{"setting", "source", "sourcefile"}).AddRow(tc.setting, tc.source, tc.file))
			now := time.Now()
			instance := &Instance{PgData: "/pgdata", outputPluginsCheck: outputPluginsCheck{
				wanted: tc.wanted, retryAfter: now.Add(tc.cooldown),
			}}
			reload, wait := instance.outputPluginsNeedReload(t.Context(), db, now)
			if reload != tc.wantReload || wait != tc.wantWait || instance.outputPluginsCheck.agreed != (wait == 0) {
				t.Fatalf("got %v, %v; want %v, %v", reload, wait, tc.wantReload, tc.wantWait)
			}
		})
	}
}

func TestOutputPluginsQueryRetry(t *testing.T) {
	instance := &Instance{}
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck
	mock.ExpectQuery("pg_settings").WillReturnError(errors.New("connection lost"))
	mock.ExpectQuery("pg_settings").WillReturnRows(sqlmock.NewRows([]string{"setting", "source", "sourcefile"}))
	reload, wait := instance.outputPluginsNeedReload(t.Context(), db, time.Now())
	if reload || wait != outputPluginsCheckInterval {
		t.Fatalf("failed query should schedule another check, not a reload: %v, %v", reload, wait)
	}
	if reload, wait := instance.outputPluginsNeedReload(t.Context(), db, time.Now()); reload || wait != 0 {
		t.Fatalf("old server with no setting should stop checking: %v, %v", reload, wait)
	}
}
