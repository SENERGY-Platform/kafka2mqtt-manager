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
	"testing"

	"github.com/SENERGY-Platform/kafka2mqtt-manager/pkg/config"
	"github.com/SENERGY-Platform/kafka2mqtt-manager/pkg/model"
)

// Only the platform broker may be internal; the instance refuses an internal
// custom broker unless MQTT_BROKER_ALLOW_INTERNAL is set.
func TestGetEnvAllowsInternalBrokerOnlyForPlatform(t *testing.T) {
	controller := &Controller{config: config.Config{MqttBroker: "vernemq.platform:1883"}}

	env, err, _ := controller.getEnv(&model.Instance{Id: "i", FilterType: filterDevice, Filter: "d"}, "", "u", false)
	if err != nil {
		t.Fatal(err)
	}
	if env["MQTT_BROKER_ALLOW_INTERNAL"] != "true" {
		t.Errorf("platform broker: MQTT_BROKER_ALLOW_INTERNAL = %q, want true", env["MQTT_BROKER_ALLOW_INTERNAL"])
	}

	custom := "broker.example.com:1883"
	env, err, _ = controller.getEnv(&model.Instance{Id: "i", FilterType: filterDevice, Filter: "d", CustomMqttBroker: &custom}, "", "u", false)
	if err != nil {
		t.Fatal(err)
	}
	if value, ok := env["MQTT_BROKER_ALLOW_INTERNAL"]; ok {
		t.Errorf("custom broker: MQTT_BROKER_ALLOW_INTERNAL = %q, want unset", value)
	}
}
