package hostenv

import (
	"cmp"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

// Models contains the model choices of a native launcher.
type Models struct {
	Default, Effort, Decision              string
	Complex, Utility, Transcribe, Realtime string
}

func ModelDefaults() Models {
	settings := Models{
		Default:    cmp.Or(os.Getenv("WINGMAN_MODEL"), os.Getenv("OPENAI_DEFAULT_MODEL")),
		Complex:    cmp.Or(os.Getenv("WINGMAN_MODEL_COMPLEX"), os.Getenv("WINGMAN_MODEL_PLAN")),
		Utility:    os.Getenv("WINGMAN_MODEL_UTILITY"),
		Transcribe: os.Getenv("WINGMAN_MODEL_TRANSCRIBE"),
		Realtime:   os.Getenv("WINGMAN_MODEL_REALTIME"),
		Decision:   strings.TrimSpace(os.Getenv("WINGMAN_MODEL_DECISION")),
	}
	switch effort := strings.ToLower(strings.TrimSpace(os.Getenv("WINGMAN_EFFORT"))); effort {
	case "none", "low", "medium", "high", "xhigh", "max":
		settings.Effort = effort
	}
	return settings
}

func ContextWindow() int {
	window, err := strconv.Atoi(strings.TrimSpace(os.Getenv("WINGMAN_CONTEXT_WINDOW")))
	if err != nil || window <= 0 {
		return 0
	}
	return window
}

type Limits struct {
	OutputTokenBudget int
	MaxTaskTokens     int64
	MaxTaskDuration   time.Duration
}

func TaskLimits() (Limits, error) {
	var limits Limits
	if value := strings.TrimSpace(os.Getenv("WINGMAN_OUTPUT_TOKEN_BUDGET")); value != "" {
		budget, err := strconv.Atoi(value)
		if err != nil || budget < 0 {
			return Limits{}, errors.New("WINGMAN_OUTPUT_TOKEN_BUDGET must be a nonnegative integer")
		}
		limits.OutputTokenBudget = budget
	}
	if value := strings.TrimSpace(os.Getenv("WINGMAN_TASK_MAX_TOKENS")); value != "" {
		limit, err := strconv.ParseInt(value, 10, 64)
		if err != nil || limit < 0 {
			return Limits{}, errors.New("WINGMAN_TASK_MAX_TOKENS must be a nonnegative integer")
		}
		limits.MaxTaskTokens = limit
	}
	if value := strings.TrimSpace(os.Getenv("WINGMAN_TASK_TIMEOUT")); value != "" {
		limit, err := time.ParseDuration(value)
		if err != nil || limit < 0 {
			return Limits{}, errors.New("WINGMAN_TASK_TIMEOUT must be a nonnegative duration, such as 20m")
		}
		limits.MaxTaskDuration = limit
	}
	return limits, nil
}
