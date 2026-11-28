package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"os"
	"path/filepath"
	"time"
)

// DeviceIDConfig 存储设备 ID 配置
type DeviceIDConfig struct {
	DeviceID  string    `json:"device_id"`
	CreatedAt time.Time `json:"created_at"`
	Version   int       `json:"version"`
}

// LoadDeviceID 从本地文件加载设备 ID，不存在则生成新的
func LoadDeviceID(configDir string) (string, error) {
	if configDir == "" {
		appDataPath := os.Getenv("APPDATA")
		if appDataPath == "" {
			appDataPath = os.Getenv("HOME")
		}
		configDir = filepath.Join(appDataPath, "OpenGV")
	}

	// 确保配置目录存在
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create config directory: %w", err)
	}

	deviceIDPath := filepath.Join(configDir, "device-id.json")

	// 尝试从文件读取已保存的 ID
	if data, err := ioutil.ReadFile(deviceIDPath); err == nil {
		var config DeviceIDConfig
		if err := json.Unmarshal(data, &config); err == nil && config.DeviceID != "" {
			return config.DeviceID, nil
		}
	}

	// ���成新的 UUID v4 格式的设备 ID
	deviceID, err := generateUUID()
	if err != nil {
		return "", fmt.Errorf("failed to generate device ID: %w", err)
	}

	// 保存新生成的 ID
	if err := SaveDeviceID(configDir, deviceID); err != nil {
		// 如果保存失败，仍然返回生成的 ID（只是本次启动有效）
		fmt.Printf("Warning: failed to save device ID: %v\n", err)
	}

	return deviceID, nil
}

// SaveDeviceID 保存设备 ID 到文件
func SaveDeviceID(configDir, deviceID string) error {
	if configDir == "" {
		appDataPath := os.Getenv("APPDATA")
		if appDataPath == "" {
			appDataPath = os.Getenv("HOME")
		}
		configDir = filepath.Join(appDataPath, "OpenGV")
	}

	if err := os.MkdirAll(configDir, 0755); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	config := DeviceIDConfig{
		DeviceID:  deviceID,
		CreatedAt: time.Now().UTC(),
		Version:   1,
	}

	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal device ID config: %w", err)
	}

	deviceIDPath := filepath.Join(configDir, "device-id.json")
	if err := ioutil.WriteFile(deviceIDPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write device ID file: %w", err)
	}

	return nil
}

// generateUUID 生成 UUID v4 格式的字符串
func generateUUID() (string, error) {
	// 生成 16 个随机字节
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}

	// 设置版本号为 4 (UUID v4)
	b[6] = (b[6] & 0x0f) | 0x40

	// 设置变体为 RFC 4122
	b[8] = (b[8] & 0x3f) | 0x80

	// 格式化为标准 UUID 字符串
	uuid := fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(b[0:4]),
		hex.EncodeToString(b[4:6]),
		hex.EncodeToString(b[6:8]),
		hex.EncodeToString(b[8:10]),
		hex.EncodeToString(b[10:16]),
	)

	return uuid, nil
}
