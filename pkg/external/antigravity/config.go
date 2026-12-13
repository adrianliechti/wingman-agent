package antigravity

import (
	"context"
	"errors"

	"github.com/adrianliechti/wingman-agent/pkg/external"
	"github.com/adrianliechti/wingman-agent/pkg/model"
)

type Options = external.Options

type AntigravityConfig struct {
	BaseURL   string
	AuthToken string

	Model  string
	Models []model.Model
}

func NewConfig(ctx context.Context, options *Options) (*AntigravityConfig, error) {
	options = external.WithDefaults(options)

	available, err := external.AvailableModels(ctx, options)

	if err != nil {
		return nil, err
	}

	// Antigravity's prompts are written for Gemini.
	var models []model.Model

	for _, m := range external.LauncherModels(available) {
		if external.IsGoogle(m.ID) {
			models = append(models, m)
		}
	}

	if len(models) == 0 {
		return nil, errors.New("the gateway offers no Gemini model for Antigravity")
	}

	return &AntigravityConfig{
		BaseURL:   options.WingmanURL,
		AuthToken: options.WingmanToken,

		Model:  models[0].ID,
		Models: models,
	}, nil
}
