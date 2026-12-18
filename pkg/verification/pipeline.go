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

package verification

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/SENERGY-Platform/go-service-base/struct-logger/attributes"
	"github.com/SENERGY-Platform/kafka2mqtt-manager/pkg/config"
	_log "github.com/SENERGY-Platform/kafka2mqtt-manager/pkg/log"
)

// Pipeline is the part of an analytics-pipeline lib.Pipeline that this service reads.
type Pipeline struct {
	Id        string             `json:"id"`
	Operators []PipelineOperator `json:"operators"`
}

// PipelineOperator.Id is the operator's node id in the pipeline, the id the operator part of an operatorId filter refers to.
type PipelineOperator struct {
	Id string `json:"id"`
}

func (p Pipeline) HasOperator(id string) bool {
	for _, operator := range p.Operators {
		if operator.Id == id {
			return true
		}
	}
	return false
}

func (*Verifier) VerifyPipeline(id string, token string, userId string, config *config.Config) (bool, error) {
	req, err := http.NewRequest("GET", config.AnalyticsPipelineUrl+"/pipeline/"+id, nil)
	if err != nil {
		_log.Logger.Error("can't create request to get pipeline", attributes.ErrorKey, err)
		return false, err
	}
	req.Header.Set("Authorization", token)
	req.Header.Set("X-UserId", userId)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		_log.Logger.Error("can't get pipeline information", attributes.ErrorKey, err)
		return false, err
	}
	if resp.StatusCode != http.StatusOK {
		payload, _ := io.ReadAll(resp.Body)
		_log.Logger.Warn("can't get pipeline information", "status_code", strconv.Itoa(resp.StatusCode), "response", string(payload))
		return false, nil
	}
	return true, nil
}

// GetPipeline is VerifyPipeline that also returns the pipeline. Like VerifyPipeline it treats every
// status other than 200 as not found; analytics-pipeline answers 403 for an id the caller may not read
// as well as for an id that does not exist. err is set only if the request fails or a 200 body can't be decoded;
// it is not logged here, the caller decides how much it matters.
func (*Verifier) GetPipeline(id string, token string, userId string, config *config.Config) (result Pipeline, found bool, err error) {
	req, err := http.NewRequest("GET", config.AnalyticsPipelineUrl+"/pipeline/"+url.PathEscape(id), nil)
	if err != nil {
		return result, false, err
	}
	req.Header.Set("Authorization", token)
	req.Header.Set("X-UserId", userId)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return result, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		payload, _ := io.ReadAll(resp.Body)
		_log.Logger.Warn("can't get pipeline information", "status_code", strconv.Itoa(resp.StatusCode), "response", string(payload))
		return result, false, nil
	}
	err = json.NewDecoder(resp.Body).Decode(&result)
	if err != nil {
		return result, false, fmt.Errorf("can't decode pipeline information: %w", err)
	}
	return result, true, nil
}
