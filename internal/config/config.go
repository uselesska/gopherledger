// Пакет config загружает конфигурацию приложения из YAML-файла.
// Реализуйте этот пакет самостоятельно.
package config

import (
	"bufio"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config содержит параметры запуска сервера.
// Изучите config.yaml и добавьте поля самостоятельно.
type Config struct {
	ServerHost             string `yaml:"server_host"`
	ServerPort             int    `yaml:"server_port"`
	LogLevel               string `yaml:"log_level"`
	AccrualIntervalSeconds int    `yaml:"accrual_interval_seconds"`
	WorkerConcurrency      int    `yaml:"worker_concurrency"`
}

// Load читает конфигурацию из файла config.yaml.
// Если файл не найден или поле не задано, применяются значения по умолчанию.
func defaultConfig() *Config {
	return &Config{
		ServerHost:             "localhost",
		ServerPort:             8080,
		LogLevel:               "info",
		AccrualIntervalSeconds: 3,
		WorkerConcurrency:      5,
	}
}

func Load() (*Config, error) {
	cfg := defaultConfig()
	path, err := findConfigFile("config.yaml")
	if err != nil {
		return cfg, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return cfg, nil
	}
	defer func() {
		log.Fatal(file.Close())
	}()

	s := bufio.NewScanner(file)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		val = strings.Trim(val, "\"'")
		switch key {
		case "server_host":
			cfg.ServerHost = val
		case "server_port":
			if v, err := strconv.Atoi(val); err == nil {
				cfg.ServerPort = v
			}
		case "log_level":
			cfg.LogLevel = val
		case "accrual_interval_seconds":
			if v, err := strconv.Atoi(val); err == nil {
				cfg.AccrualIntervalSeconds = v
			}
		case "worker_concurrency":
			if v, err := strconv.Atoi(val); err == nil {
				cfg.WorkerConcurrency = v
			}
		}
	}
	return cfg, nil
}

func (c *Config) Addr() string {
	return c.ServerHost + ":" + strconv.Itoa(c.ServerPort)
}

func findConfigFile(name string) (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for dir := wd; ; dir = filepath.Dir(dir) {
		candidate := filepath.Join(dir, name)
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
	}
	return "", os.ErrNotExist
}
