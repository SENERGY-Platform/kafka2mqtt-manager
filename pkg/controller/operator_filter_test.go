/*
 * Copyright 2026 InfAI (CC SES)
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *    http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/SENERGY-Platform/kafka2mqtt-manager/pkg/config"
	_log "github.com/SENERGY-Platform/kafka2mqtt-manager/pkg/log"
	"github.com/SENERGY-Platform/kafka2mqtt-manager/pkg/model"
	"github.com/SENERGY-Platform/kafka2mqtt-manager/pkg/verification"
	permv2 "github.com/SENERGY-Platform/permissions-v2/pkg/client"
	permv2model "github.com/SENERGY-Platform/permissions-v2/pkg/model"
)

const testToken = "Bearer secret-test-token"
const testUser = "user-1"

// pipelineServer stands in for analytics-pipeline: GET /pipeline/{id} answers 200 with the
// pipeline, 403 for an unknown id like the real service, and drops the connection for a broken id.
type pipelineServer struct {
	pipelines map[string]verification.Pipeline
	broken    map[string]bool
	invalid   map[string]bool

	mux       sync.Mutex
	requested []string
}

func (this *pipelineServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	this.mux.Lock()
	this.requested = append(this.requested, r.URL.Path)
	this.mux.Unlock()
	id := strings.TrimPrefix(r.URL.Path, "/pipeline/")
	switch {
	case this.broken[id]:
		conn, _, _ := w.(http.Hijacker).Hijack()
		_ = conn.Close()
	case this.invalid[id]:
		_, _ = w.Write([]byte("not json"))
	default:
		p, ok := this.pipelines[id]
		if !ok {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(p)
	}
}

func (this *pipelineServer) Requested() []string {
	this.mux.Lock()
	defer this.mux.Unlock()
	return append([]string{}, this.requested...)
}

type memoryDb struct {
	instances map[string]model.Instance
}

func (this *memoryDb) ListInstances(_ context.Context, _ int64, offset int64, _ string, _ bool, _ string, _ bool, _ []string) (result []model.Instance, err error) {
	if offset > 0 {
		return nil, nil
	}
	for _, instance := range this.instances {
		result = append(result, instance)
	}
	return result, nil
}

func (this *memoryDb) GetInstance(_ context.Context, id string) (instance model.Instance, exists bool, err error) {
	instance, exists = this.instances[id]
	return instance, exists, nil
}

func (this *memoryDb) SetInstance(_ context.Context, instance model.Instance) error {
	this.instances[instance.Id] = instance
	return nil
}

func (this *memoryDb) GetInstances(_ context.Context, ids []string) (result []model.Instance, allExist bool, err error) {
	panic("not used")
}

func (this *memoryDb) RemoveInstances(_ context.Context, ids []string) error {
	panic("not used")
}

// recordingDeployment keeps the environment of the last created or updated container.
type recordingDeployment struct {
	env map[string]string
}

func (this *recordingDeployment) CreateContainer(name string, _ string, _ string, env map[string]string, _ bool) (id string, err error) {
	this.env = env
	return name, nil
}

func (this *recordingDeployment) UpdateContainer(_ string, name string, _ string, _ string, env map[string]string, _ bool) (newId string, err error) {
	this.env = env
	return name, nil
}

func (this *recordingDeployment) RemoveContainer(id string) (err error) {
	panic("not used")
}

func (this *recordingDeployment) ContainerExists(id string) (exists bool, err error) {
	return false, nil
}

// grantingPermissions allows everything; any other permissions-v2 call panics.
type grantingPermissions struct {
	permv2.Client
}

func (grantingPermissions) CheckPermission(_ string, _ string, _ string, _ ...permv2model.Permission) (access bool, err error, code int) {
	return true, nil, http.StatusOK
}

func (grantingPermissions) SetPermission(_ string, _ string, _ string, permissions permv2model.ResourcePermissions) (result permv2model.ResourcePermissions, err error, code int) {
	return permissions, nil, http.StatusOK
}

type operatorFilterSetup struct {
	controller *Controller
	pipelines  *pipelineServer
	db         *memoryDb
	deployment *recordingDeployment
	logs       *bytes.Buffer
}

// newOperatorFilterSetup serves pipeline "pipe-1" with operators "op-1" and "op-2".
func newOperatorFilterSetup(t *testing.T, verifyInput bool, handling string) operatorFilterSetup {
	t.Helper()
	pipelines := &pipelineServer{
		pipelines: map[string]verification.Pipeline{
			"pipe-1": {Id: "pipe-1", Operators: []verification.PipelineOperator{{Id: "op-1"}, {Id: "op-2"}}},
		},
		broken:  map[string]bool{"broken": true},
		invalid: map[string]bool{"invalid": true},
	}
	server := httptest.NewServer(pipelines)
	t.Cleanup(server.Close)

	logs := &bytes.Buffer{}
	previousLogger := _log.Logger
	_log.Logger = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	t.Cleanup(func() { _log.Logger = previousLogger })

	db := &memoryDb{instances: map[string]model.Instance{}}
	deployment := &recordingDeployment{}
	return operatorFilterSetup{
		controller: &Controller{
			db:               db,
			deploymentClient: deployment,
			config: config.Config{
				VerifyInput:             verifyInput,
				AnalyticsPipelineUrl:    server.URL,
				SwappedFilterIdHandling: handling,
				MqttBroker:              "broker:1883",
			},
			verifier: verification.New(nil),
			permv2:   grantingPermissions{},
		},
		pipelines:  pipelines,
		db:         db,
		deployment: deployment,
		logs:       logs,
	}
}

func operatorInstance(filter string) model.Instance {
	return model.Instance{Name: "n", FilterType: filterOperator, Filter: filter, Topic: "t", Offset: "largest"}
}

// warnRecords returns the logged WARN records with the given message.
func (this operatorFilterSetup) warnRecords(t *testing.T, msg string) (result []map[string]any) {
	t.Helper()
	for _, record := range this.levelRecords(t, "WARN") {
		if record["msg"] == msg {
			result = append(result, record)
		}
	}
	return result
}

// levelRecords returns the logged records of the given level.
func (this operatorFilterSetup) levelRecords(t *testing.T, level string) (result []map[string]any) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(this.logs.String()), "\n") {
		if line == "" {
			continue
		}
		record := map[string]any{}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line is not json: %s", line)
		}
		if record["level"] == level {
			result = append(result, record)
		}
	}
	return result
}

func TestCreateInstanceKeepsCorrectOperatorFilterWithoutExtraRequest(t *testing.T) {
	s := newOperatorFilterSetup(t, true, config.SwappedFilterIdHandlingReject)

	result, err, code := s.controller.CreateInstance(operatorInstance("pipe-1:op-1"), testUser, testToken)
	if err != nil {
		t.Fatalf("code %d: %v", code, err)
	}
	if got := s.db.instances[result.Id].Filter; got != "pipe-1:op-1" {
		t.Errorf("stored filter = %q, want pipe-1:op-1", got)
	}
	if got := s.deployment.env["FILTER_QUERY"]; got != `.pipeline_id=="pipe-1"and.operator_id=="op-1"` {
		t.Errorf("FILTER_QUERY = %s", got)
	}
	if got := s.pipelines.Requested(); !reflect.DeepEqual(got, []string{"/pipeline/pipe-1"}) {
		t.Errorf("requested %v, want only /pipeline/pipe-1", got)
	}
}

func TestCreateInstanceRejectsSwappedOperatorFilter(t *testing.T) {
	s := newOperatorFilterSetup(t, true, config.SwappedFilterIdHandlingReject)

	_, err, code := s.controller.CreateInstance(operatorInstance("op-1:pipe-1"), testUser, testToken)
	if code != http.StatusBadRequest {
		t.Fatalf("code = %d (%v), want 400", code, err)
	}
	want := `filter "op-1:pipe-1" looks like "<operator id>:<pipeline id>"; this field expects "<pipeline id>:<operator id>"`
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %s", err, want)
	}
	if len(s.db.instances) != 0 || s.deployment.env != nil {
		t.Errorf("rejected instance was stored or deployed: %v", s.db.instances)
	}
	records := s.warnRecords(t, "swapped operator filter rejected")
	if len(records) != 1 || records[0]["filter"] != "op-1:pipe-1" || records[0]["handling"] != "reject" {
		t.Errorf("warn records = %v", records)
	}
	if strings.Contains(s.logs.String(), "secret-test-token") {
		t.Errorf("logs contain the token: %s", s.logs.String())
	}
}

// Without a value the controller rejects, as config.Load would default to.
func TestCreateInstanceRejectsSwappedOperatorFilterWhenHandlingUnset(t *testing.T) {
	s := newOperatorFilterSetup(t, true, "")

	_, err, code := s.controller.CreateInstance(operatorInstance("op-1:pipe-1"), testUser, testToken)
	if code != http.StatusBadRequest {
		t.Fatalf("code = %d (%v), want 400", code, err)
	}
}

func TestCreateInstanceCorrectsSwappedOperatorFilter(t *testing.T) {
	s := newOperatorFilterSetup(t, true, config.SwappedFilterIdHandlingCorrect)

	result, err, code := s.controller.CreateInstance(operatorInstance("op-1:pipe-1"), testUser, testToken)
	if err != nil {
		t.Fatalf("code %d: %v", code, err)
	}
	if result.Filter != "pipe-1:op-1" {
		t.Errorf("returned filter = %q, want pipe-1:op-1", result.Filter)
	}
	if got := s.db.instances[result.Id].Filter; got != "pipe-1:op-1" {
		t.Errorf("stored filter = %q, want pipe-1:op-1", got)
	}
	if got := s.deployment.env["FILTER_QUERY"]; got != `.pipeline_id=="pipe-1"and.operator_id=="op-1"` {
		t.Errorf("FILTER_QUERY = %s", got)
	}
	records := s.warnRecords(t, "swapped operator filter corrected")
	if len(records) != 1 || records[0]["filter"] != "op-1:pipe-1" || records[0]["handling"] != "correct" || records[0]["corrected_filter"] != "pipe-1:op-1" {
		t.Errorf("warn records = %v", records)
	}
	if strings.Contains(s.logs.String(), "secret-test-token") {
		t.Errorf("logs contain the token: %s", s.logs.String())
	}
}

func TestSetInstanceCorrectsSwappedOperatorFilter(t *testing.T) {
	s := newOperatorFilterSetup(t, true, config.SwappedFilterIdHandlingCorrect)
	existing := operatorInstance("pipe-1:op-2")
	existing.Id = idPrefix + "existing"
	existing.UserId = testUser
	s.db.instances[existing.Id] = existing

	update := operatorInstance("op-1:pipe-1")
	update.Id = existing.Id
	err, code := s.controller.SetInstance(update, testUser, testToken)
	if err != nil {
		t.Fatalf("code %d: %v", code, err)
	}
	if got := s.db.instances[existing.Id].Filter; got != "pipe-1:op-1" {
		t.Errorf("stored filter = %q, want pipe-1:op-1", got)
	}
	if got := s.deployment.env["FILTER_QUERY"]; got != `.pipeline_id=="pipe-1"and.operator_id=="op-1"` {
		t.Errorf("FILTER_QUERY = %s", got)
	}
}

func TestSetInstanceRejectsSwappedOperatorFilter(t *testing.T) {
	s := newOperatorFilterSetup(t, true, config.SwappedFilterIdHandlingReject)
	existing := operatorInstance("pipe-1:op-2")
	existing.Id = idPrefix + "existing"
	existing.UserId = testUser
	s.db.instances[existing.Id] = existing

	update := operatorInstance("op-1:pipe-1")
	update.Id = existing.Id
	err, code := s.controller.SetInstance(update, testUser, testToken)
	if code != http.StatusBadRequest {
		t.Fatalf("code = %d (%v), want 400", code, err)
	}
	if got := s.db.instances[existing.Id].Filter; got != "pipe-1:op-2" {
		t.Errorf("stored filter = %q, want unchanged pipe-1:op-2", got)
	}
}

func TestCreateInstanceAnswersNotFoundForUnknownOperatorFilter(t *testing.T) {
	for _, filter := range []string{
		"op-x:unknown", // neither part is a pipeline
		"op-9:pipe-1",  // second part is a pipeline, but without that operator
		"op-1:",        // empty pipeline part
	} {
		t.Run(filter, func(t *testing.T) {
			s := newOperatorFilterSetup(t, true, config.SwappedFilterIdHandlingCorrect)

			_, err, code := s.controller.CreateInstance(operatorInstance(filter), testUser, testToken)
			if code != http.StatusNotFound || err == nil || err.Error() != "filtered pipeline not found" {
				t.Errorf("code = %d, err = %v, want 404 filtered pipeline not found", code, err)
			}
			if len(s.db.instances) != 0 {
				t.Errorf("instance was stored: %v", s.db.instances)
			}
		})
	}
}

// The probe only diagnoses: when it fails, the request keeps the 404 it got before the probe existed.
func TestCreateInstanceAnswersNotFoundWhenSwapProbeFails(t *testing.T) {
	for _, filter := range []string{"op-1:broken", "op-1:invalid"} {
		t.Run(filter, func(t *testing.T) {
			s := newOperatorFilterSetup(t, true, config.SwappedFilterIdHandlingCorrect)

			_, err, code := s.controller.CreateInstance(operatorInstance(filter), testUser, testToken)
			if code != http.StatusNotFound || err == nil || err.Error() != "filtered pipeline not found" {
				t.Errorf("code = %d, err = %v, want 404 filtered pipeline not found", code, err)
			}
			if len(s.db.instances) != 0 {
				t.Errorf("instance was stored: %v", s.db.instances)
			}
			records := s.warnRecords(t, "can't check operator filter for swapped ids")
			if len(records) != 1 || records[0]["filter"] != filter || records[0]["error"] == nil {
				t.Errorf("warn records = %v", records)
			}
			// CreateInstance logs every failed getEnv as "can't get env"; the probe adds no ERROR of its own.
			for _, record := range s.levelRecords(t, "ERROR") {
				if record["msg"] != "can't get env" {
					t.Errorf("unexpected error record: %v", record)
				}
			}
		})
	}
}

func TestCreateInstanceWithoutVerificationKeepsSwappedOperatorFilter(t *testing.T) {
	s := newOperatorFilterSetup(t, false, config.SwappedFilterIdHandlingCorrect)

	result, err, code := s.controller.CreateInstance(operatorInstance("op-1:pipe-1"), testUser, testToken)
	if err != nil {
		t.Fatalf("code %d: %v", code, err)
	}
	if got := s.db.instances[result.Id].Filter; got != "op-1:pipe-1" {
		t.Errorf("stored filter = %q, want unchanged op-1:pipe-1", got)
	}
	if got := s.deployment.env["FILTER_QUERY"]; got != `.pipeline_id=="op-1"and.operator_id=="pipe-1"` {
		t.Errorf("FILTER_QUERY = %s", got)
	}
	if got := s.pipelines.Requested(); len(got) != 0 {
		t.Errorf("requested %v, want none", got)
	}
}

// A stored instance is recreated as it is, even with a swapped filter and verification on.
func TestEnsureAllInstancesDeployedKeepsStoredSwappedOperatorFilter(t *testing.T) {
	s := newOperatorFilterSetup(t, true, config.SwappedFilterIdHandlingReject)
	stored := operatorInstance("op-1:pipe-1")
	stored.Id = idPrefix + "stored"
	stored.UserId = testUser
	s.db.instances[stored.Id] = stored

	if err := s.controller.EnsureAllInstancesDeployed(); err != nil {
		t.Fatal(err)
	}
	if got := s.db.instances[stored.Id].Filter; got != "op-1:pipe-1" {
		t.Errorf("stored filter = %q, want unchanged op-1:pipe-1", got)
	}
	if got := s.deployment.env["FILTER_QUERY"]; got != `.pipeline_id=="op-1"and.operator_id=="pipe-1"` {
		t.Errorf("FILTER_QUERY = %s", got)
	}
	if got := s.pipelines.Requested(); len(got) != 0 {
		t.Errorf("requested %v, want none", got)
	}
}
