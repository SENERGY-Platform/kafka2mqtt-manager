/*
 * Copyright 2021 InfAI (CC SES)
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
	"errors"
	"fmt"
	"github.com/SENERGY-Platform/permissions-v2/pkg/client"

	"github.com/SENERGY-Platform/go-service-base/struct-logger/attributes"
	"github.com/SENERGY-Platform/kafka2mqtt-manager/pkg/config"
	_log "github.com/SENERGY-Platform/kafka2mqtt-manager/pkg/log"
	"github.com/SENERGY-Platform/kafka2mqtt-manager/pkg/model"
	"github.com/SENERGY-Platform/kafka2mqtt-manager/pkg/util"
	permv2 "github.com/SENERGY-Platform/permissions-v2/pkg/model"

	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/hashicorp/go-uuid"
)

const idPrefix = "urn:infai:ses:broker-export:"
const containerNamePrefix = "k2m-"
const filterDevice = "deviceId"
const filterImport = "import_id"
const filterOperator = "operatorId"

func (this *Controller) ListInstances(token string, limit int64, offset int64, sort string, asc bool, search string, includeGenerated bool) (results []model.Instance, total int, err error, errCode int) {
	ids, err, errCode := this.permv2.ListAccessibleResourceIds(token, Permv2topic, permv2.ListOptions{}, permv2.Read)
	if err != nil {
		return nil, 0, err, errCode
	}
	ctx, _ := getTimeoutContext()
	results, err = this.db.ListInstances(ctx, limit, offset, sort, asc, search, includeGenerated, ids)
	if err != nil {
		return results, 0, err, http.StatusInternalServerError
	}
	return results, len(ids), nil, http.StatusOK
}

func (this *Controller) ReadInstance(token string, id string) (result model.Instance, err error, errCode int) {
	ok, err, errCode := this.permv2.CheckPermission(token, Permv2topic, id, permv2.Read)
	if err != nil {
		return result, err, errCode
	}
	if !ok {
		return result, fmt.Errorf("not found"), http.StatusNotFound
	}
	ctx, _ := getTimeoutContext()
	result, exists, err := this.db.GetInstance(ctx, id)
	if !exists {
		return result, err, http.StatusNotFound
	}
	if err != nil {
		return result, err, http.StatusInternalServerError
	}
	return result, nil, http.StatusOK
}

func (this *Controller) CreateInstance(instance model.Instance, userId string, token string) (result model.Instance, err error, code int) {
	if instance.Id != "" {
		return result, errors.New("explicit setting of id not allowed"), http.StatusBadRequest
	}
	id, err := uuid.GenerateUUID()
	if err != nil {
		return result, err, http.StatusInternalServerError
	}
	instance.Id = idPrefix + id
	instance.UserId = userId

	env, err, code := this.getEnv(&instance, token, userId, true)
	if err != nil {
		_log.Logger.Error("can't get env", attributes.ErrorKey, err)
		return result, err, code
	}

	instance.ServiceId, err = this.deploymentClient.CreateContainer(containerNamePrefix+strings.TrimPrefix(instance.Id, idPrefix), this.config.TransferImage, instance.UserId, env, true)
	if err != nil {
		return result, err, http.StatusInternalServerError
	}

	now := time.Now()
	instance.CreatedAt = now
	instance.UpdatedAt = now
	ctx, _ := getTimeoutContext()
	err = this.db.SetInstance(ctx, instance)
	if err != nil {
		return result, err, http.StatusInternalServerError
	}
	_, err, _ = this.permv2.SetPermission(client.InternalAdminToken, Permv2topic, instance.Id, permv2.ResourcePermissions{
		UserPermissions: map[string]permv2.PermissionsMap{
			instance.UserId: {
				Read:         true,
				Write:        true,
				Execute:      true,
				Administrate: true,
			},
		},
		RolePermissions: map[string]permv2.PermissionsMap{
			"admin": {
				Read:         true,
				Write:        true,
				Execute:      true,
				Administrate: true,
			},
		},
	})
	if err != nil {
		return result, err, http.StatusInternalServerError
	}
	return instance, nil, http.StatusOK
}

func (this *Controller) SetInstance(instance model.Instance, userId string, token string) (err error, code int) {
	ok, err, errCode := this.permv2.CheckPermission(token, Permv2topic, instance.Id, permv2.Write)
	if err != nil {
		return err, errCode
	}
	if !ok {
		return fmt.Errorf("not found"), http.StatusNotFound
	}
	ctx, _ := getTimeoutContext()
	existing, exists, err := this.db.GetInstance(ctx, instance.Id)
	if !exists {
		return errors.New("not found"), http.StatusNotFound
	}
	if err != nil {
		return err, http.StatusInternalServerError
	}
	instance.UserId = existing.UserId

	env, err, code := this.getEnv(&instance, token, userId, true)
	if err != nil {
		return err, code
	}

	if (existing.Offset != instance.Offset) || (existing.Offset == "smallest" && !reflect.DeepEqual(existing.Values, instance.Values)) {
		err = refreshConsumerGroupId(instance, env)
		if err != nil {
			return err, http.StatusInternalServerError
		}
	}

	instance.ServiceId, err = this.deploymentClient.UpdateContainer(existing.ServiceId, containerNamePrefix+strings.TrimPrefix(instance.Id, idPrefix), this.config.TransferImage, instance.UserId, env, true)
	if err != nil {
		return err, http.StatusInternalServerError
	}
	instance.UpdatedAt = time.Now()
	ctx, _ = getTimeoutContext()
	err = this.db.SetInstance(ctx, instance)
	if err != nil {
		return err, http.StatusInternalServerError
	}
	return nil, http.StatusOK
}

func (this *Controller) DeleteInstances(token string, ids []string) (err error, errCode int) {
	access, err, errCode := this.permv2.CheckMultiplePermissions(token, Permv2topic, ids, permv2.Administrate)
	if err != nil {
		return err, errCode
	}
	for _, ok := range access {
		if !ok {
			return errors.New("not found"), http.StatusNotFound
		}
	}
	ctx, _ := getTimeoutContext()
	instances, exists, err := this.db.GetInstances(ctx, ids)
	if !exists {
		return errors.New("not found"), http.StatusNotFound
	}
	if err != nil {
		return err, http.StatusInternalServerError
	}
	for i := range instances {
		err = this.deploymentClient.RemoveContainer(instances[i].ServiceId)
		if err != nil {
			return err, http.StatusInternalServerError
		}
		ctx, _ := getTimeoutContext()
		err = this.db.RemoveInstances(ctx, []string{instances[i].Id})
		if err != nil {
			return err, http.StatusInternalServerError
		}
		err, _ = this.permv2.RemoveResource(client.InternalAdminToken, Permv2topic, instances[i].Id)
		if err != nil {
			return err, http.StatusInternalServerError
		}
	}

	return nil, http.StatusNoContent
}

func (this *Controller) EnsureAllInstancesDeployed() (err error) {
	var offset int64 = 0
	var batchSize int64 = 100
	for {
		ctx, _ := util.GetTimeoutContext()
		instances, err := this.db.ListInstances(ctx, batchSize, offset, "name", true, "", true, nil)
		if err != nil {
			return err
		}
		offset += int64(len(instances))
		for _, instance := range instances {
			exists, err := this.deploymentClient.ContainerExists(instance.ServiceId)
			if err != nil {
				return err
			}
			if exists {
				_log.Logger.Info("instance still exists", "instance_id", instance.Id)
				continue
			}
			_log.Logger.Info("recreating instance", "instance_id", instance.Id)
			env, err, _ := this.getEnv(&instance, "", instance.UserId, false)
			if err != nil {
				return err
			}
			instance.ServiceId, err = this.deploymentClient.CreateContainer(containerNamePrefix+strings.TrimPrefix(instance.Id, idPrefix), this.config.TransferImage, instance.UserId, env, true)
			if err != nil {
				return err
			}
			ctx, _ := util.GetTimeoutContext()
			err = this.db.SetInstance(ctx, instance)
			if err != nil {
				return err
			}
		}
		if len(instances) < int(batchSize) {
			return nil // done
		}
	}
}

func (this *Controller) getEnv(instance *model.Instance, token string, userId string, verify bool) (m map[string]string, err error, code int) {
	m = map[string]string{}
	m["KAFKA_BOOTSTRAP"] = this.config.KafkaBootstrap
	m["KAFKA_TOPIC"] = instance.Topic
	m["KAFKA_GROUP_ID"] = instance.Id
	m["KAFKA_OFFSET"] = instance.Offset
	m["FILTER_QUERY"] = "."
	switch instance.FilterType {
	case filterDevice:
		if this.config.VerifyInput && verify {
			ok, err := this.verifier.VerifyDevice(instance.Filter, token, &this.config)
			if err != nil {
				return nil, err, http.StatusInternalServerError
			}
			if !ok {
				return nil, errors.New("filtered device not found"), http.StatusNotFound
			}
		}
		m["FILTER_QUERY"] += "device_id==\"" + instance.Filter + "\""
	case filterOperator:
		// Filter is "<pipeline id>:<operator id>". analytics-flow-engine's pipeline request lists the
		// same output in filterIds as "<operator id>:<pipeline id>", and stored data holds both orders,
		// so a swapped value is detected below instead of the format being changed.
		parts := strings.Split(instance.Filter, ":")
		if len(parts) != 2 {
			return m, errors.New("filterType is operatorId, but filter has not exactly two parts"), http.StatusBadRequest
		}
		if this.config.VerifyInput && verify {
			ok, err := this.verifier.VerifyPipeline(parts[0], token, userId, &this.config)
			if err != nil {
				return nil, err, http.StatusInternalServerError
			}
			if !ok {
				// Only on this failure path, so a correct filter costs no extra request. Without
				// verification, at startup or with verify_input off, a swapped filter goes through unchanged.
				if !this.isSwappedOperatorFilter(parts, token, userId) {
					return nil, errors.New("filtered pipeline not found"), http.StatusNotFound
				}
				received := instance.Filter
				corrected := parts[1] + ":" + parts[0]
				if this.config.SwappedFilterIdHandling != config.SwappedFilterIdHandlingCorrect {
					_log.Logger.Warn("swapped operator filter rejected", "instance_id", instance.Id, "user_id", userId, "filter", received, "handling", config.SwappedFilterIdHandlingReject)
					return nil, fmt.Errorf("filter %q looks like \"<operator id>:<pipeline id>\"; this field expects \"<pipeline id>:<operator id>\"", received), http.StatusBadRequest
				}
				_log.Logger.Warn("swapped operator filter corrected", "instance_id", instance.Id, "user_id", userId, "filter", received, "handling", config.SwappedFilterIdHandlingCorrect, "corrected_filter", corrected)
				instance.Filter = corrected
				parts = []string{parts[1], parts[0]}
			}
		}
		m["FILTER_QUERY"] += "pipeline_id==\"" + parts[0] + "\"and.operator_id==\"" + parts[1] + "\""
	case filterImport:
		if this.config.VerifyInput && verify {
			ok, err := this.verifier.VerifyImport(instance.Filter, token, userId, &this.config)
			if err != nil {
				return nil, err, http.StatusInternalServerError
			}
			if !ok {
				return nil, errors.New("filtered import not found"), http.StatusNotFound
			}
		}
		m["FILTER_QUERY"] += "import_id==\"" + instance.Filter + "\""
	default:
		return m, errors.New("unknown filterType"), http.StatusBadRequest
	}
	baseTopic := "export/" + instance.UserId + "/" + instance.Id + "/"
	if instance.CustomMqttBroker != nil {
		m["MQTT_BROKER"] = *instance.CustomMqttBroker
		if instance.CustomMqttUser != nil {
			m["MQTT_USER"] = *instance.CustomMqttUser
		}
		if instance.CustomMqttPassword != nil {
			m["MQTT_PW"] = *instance.CustomMqttPassword
		}
		if instance.CustomMqttBaseTopic != nil {
			baseTopic = *instance.CustomMqttBaseTopic
			if !strings.HasSuffix(baseTopic, "/") && len(baseTopic) > 0 {
				baseTopic += "/"
				instance.CustomMqttBaseTopic = &baseTopic
				_log.Logger.Debug("normalized custom mqtt base topic", "base_topic", baseTopic, "custom_mqtt_base_topic", *instance.CustomMqttBaseTopic)
			}
		}
	} else {
		if instance.CustomMqttUser != nil || instance.CustomMqttPassword != nil || instance.CustomMqttBaseTopic != nil {
			return nil, errors.New("must not set custom mqtt options with default broker"), http.StatusBadRequest
		}
		m["MQTT_BROKER"] = this.config.MqttBroker
		// The instance refuses internal broker addresses unless told otherwise;
		// only the platform broker gets this, never a custom one.
		m["MQTT_BROKER_ALLOW_INTERNAL"] = "true"
		m["MQTT_USER"] = this.config.MqttUser
		m["MQTT_PW"] = this.config.MqttPw
	}
	m["MQTT_CLIENT_ID"] = instance.Id
	m["MQTT_QOS"] = "1"
	m["MQTT_TOPIC_MAPPING"] = "["
	for i := range instance.Values {
		m["MQTT_TOPIC_MAPPING"] += "{\"query\":\"." + instance.Values[i].Path + "\",\"topic\":\"" + baseTopic + instance.Values[i].Name + "\"}"
		if i < len(instance.Values)-1 {
			m["MQTT_TOPIC_MAPPING"] += ","
		}
	}
	m["MQTT_TOPIC_MAPPING"] += "]"
	m["DEBUG"] = "true"

	return m, nil, http.StatusOK
}

// isSwappedOperatorFilter reports whether parts, given as "<pipeline id>:<operator id>", are an operator
// output in the opposite order: parts[1] is a pipeline the caller can read and it has an operator parts[0].
// The check only diagnoses a request that already failed, so a failing lookup counts as not swapped
// and the request keeps its original answer.
func (this *Controller) isSwappedOperatorFilter(parts []string, token string, userId string) bool {
	// An empty part names no pipeline or operator, so there is nothing to probe.
	if parts[0] == "" || parts[1] == "" {
		return false
	}
	pipeline, found, err := this.verifier.GetPipeline(parts[1], token, userId, &this.config)
	if err != nil {
		_log.Logger.Warn("can't check operator filter for swapped ids", "filter", parts[0]+":"+parts[1], attributes.ErrorKey, err)
		return false
	}
	return found && pipeline.HasOperator(parts[0])
}

func refreshConsumerGroupId(instance model.Instance, env map[string]string) error {
	id, err := uuid.GenerateUUID()
	if err != nil {
		return err
	}
	env["KAFKA_GROUP_ID"] = instance.Id + "_" + id
	return nil
}
