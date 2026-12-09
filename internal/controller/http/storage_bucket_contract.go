package http

import (
	"encoding/json"
	"math"
	"net"
	"strconv"
	"strings"

	"oneimg/internal/domain"
	"oneimg/internal/service"
)

var bucketConfigFields = map[string]map[string]string{
	"s3":       {"s3_endpoint": "endpoint", "s3_bucket": "bucket", "s3_region": "region", "s3_access_key": "access_key", "s3_secret_key": "secret_key"},
	"r2":       {"r2_endpoint": "endpoint", "r2_bucket": "bucket", "r2_access_key": "access_key", "r2_secret_key": "secret_key", "r2_cdn_domain": "cdn_domain", "r2_cdn_mode": "cdn_mode"},
	"webdav":   {"webdav_url": "endpoint", "webdav_user": "username", "webdav_pass": "password"},
	"ftp":      {"ftp_host": "endpoint", "ftp_user": "username", "ftp_pass": "password"},
	"telegram": {"tg_bot_token": "token", "tg_receivers": "chat_id"},
}

type storageBucketRequest map[string]json.RawMessage

func (request storageBucketRequest) command(requireCapacity bool) (service.StorageBucketCommand, error) {
	var command service.StorageBucketCommand
	for key, dest := range map[string]*string{"name": &command.Name, "type": &command.Type, "public_base_url": &command.PublicBaseURL} {
		if raw, exists := request[key]; exists && json.Unmarshal(raw, dest) != nil {
			return command, domain.Wrap(domain.KindValidation, "存储源参数无效", nil)
		}
	}
	command.Type = strings.ToLower(strings.TrimSpace(command.Type))
	if raw, exists := request["id"]; exists {
		id, err := storageRequestInt(raw)
		if err != nil || id < 0 {
			return command, domain.Wrap(domain.KindValidation, "存储桶 ID 无效", nil)
		}
		command.ID = id
	}
	command.Config = make(map[string]string)
	var nested map[string]json.RawMessage
	if raw, exists := request["config"]; exists && json.Unmarshal(raw, &nested) != nil {
		return command, domain.Wrap(domain.KindValidation, "存储源配置无效", nil)
	}
	for key, raw := range nested {
		var value string
		if json.Unmarshal(raw, &value) == nil {
			command.Config[key] = value
		}
	}
	for _, providerFields := range bucketConfigFields {
		for upstream, normalized := range providerFields {
			if command.Type != "" && bucketConfigFields[command.Type][upstream] == "" {
				continue
			}
			raw, ok := request[upstream]
			if !ok {
				raw, ok = nested[upstream]
			}
			if !ok {
				continue
			}
			var value string
			if json.Unmarshal(raw, &value) != nil {
				return command, domain.Wrap(domain.KindValidation, "存储源配置无效", nil)
			}
			command.Config[normalized] = value
		}
	}
	if raw, ok := request["ftp_port"]; ok || len(nested["ftp_port"]) != 0 {
		if !ok {
			raw = nested["ftp_port"]
		}
		port, err := storageRequestInt(raw)
		host := strings.TrimSpace(command.Config["endpoint"])
		if err != nil || port < 1 || port > 65535 || host == "" {
			return command, domain.Wrap(domain.KindValidation, "FTP 端口必须是 1-65535 之间的整数", nil)
		}
		command.Config["endpoint"] = net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
	}
	if requireCapacity && command.Type != "telegram" {
		capacity, err := storageCapacity(request["capacity"])
		if err != nil {
			return command, err
		}
		command.Capacity = capacity
	}
	return command, nil
}

func storageRequestInt(raw json.RawMessage) (int, error) {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		value = string(raw)
	}
	if value == "" {
		return 0, nil
	}
	return strconv.Atoi(strings.TrimSpace(value))
}

func storageCapacity(raw json.RawMessage) (int64, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		gib, err := strconv.ParseFloat(text, 64)
		bytes := math.Round(gib*100) / 100 * (1 << 30)
		if err == nil && bytes >= 1 && bytes < math.Exp2(63) {
			return int64(bytes), nil
		}
	} else {
		// The rewrite previously accepted a byte count as a JSON number.
		var bytes int64
		if json.Unmarshal(raw, &bytes) == nil && bytes > 0 {
			return bytes, nil
		}
	}
	return 0, domain.Wrap(domain.KindValidation, "存储容量必须大于 0", nil)
}

type storageBucketResponse struct {
	service.StorageBucketResult
	Config map[string]any `json:"config"`
}

func bucketResponse(bucket service.StorageBucketResult) storageBucketResponse {
	config := make(map[string]any)
	for upstream, normalized := range bucketConfigFields[bucket.Type] {
		value, ok := bucket.Config[normalized]
		if ok {
			config[upstream] = value
		}
	}
	if bucket.Type == "ftp" {
		if host, portText, err := net.SplitHostPort(bucket.Config["endpoint"]); err == nil {
			port, _ := strconv.Atoi(portText)
			config["ftp_host"], config["ftp_port"] = host, port
		} else {
			config["ftp_port"] = 21
		}
	}
	return storageBucketResponse{StorageBucketResult: bucket, Config: config}
}
