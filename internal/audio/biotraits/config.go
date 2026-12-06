package biotraits

import (
	"encoding/json"
	"fmt"
	"os"
)

// Config is the config.json of a bio_lingware classifier. Age has a
// confidence_threshold, gender does not (0).
type Config struct {
	ModelVersion        string  `json:"model_version"`
	Threshold           float32 `json:"threshold"`
	ConfidenceThreshold float32 `json:"confidence_threshold"`
}

// ReadConfig reads and checks config.json: a threshold outside (0,1) means the wrong model.
func ReadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return parseConfig(path, data)
}

func parseConfig(path string, data []byte) (Config, error) {
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("biotraits: %s: %w", path, err)
	}
	if c.Threshold <= 0 || c.Threshold >= 1 || c.ConfidenceThreshold < 0 || c.ConfidenceThreshold >= 1 {
		return Config{}, fmt.Errorf("biotraits: %s: thresholds %v/%v outside (0,1)", path, c.Threshold, c.ConfidenceThreshold)
	}
	if c.ModelVersion == "" {
		c.ModelVersion = "unknown"
	}
	return c, nil
}
