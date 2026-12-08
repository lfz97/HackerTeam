package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v2"
)

// UpdateModelFields 覆盖配置文件中的 model 字段并重新序列化写回（不保留原 YAML 注释）。
func UpdateModelFields(path string, vals map[string]string) error {
	cfg, err := LoadConfig(path)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg.Model.Model = vals["model"]
	cfg.Model.BaseURL = vals["baseurl"]
	cfg.Model.APIKey = vals["apikey"]
	cfg.Model.APIType = vals["apitype"]
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal config: %v", err)
	}
	return os.WriteFile(path, data, 0600)
}
