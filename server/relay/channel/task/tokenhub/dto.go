package tokenhub

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// The two documented submit bodies are modelled separately instead of with one
// optional-field struct: the text body carries prompt + aspect_ratio + options,
// the image body replaces prompt/aspect_ratio with contents[]. A single struct
// would have to guess which empty fields the provider tolerates.
type textToVideoRequest struct {
	Model    string         `json:"model"`
	Prompt   string         `json:"prompt"`
	Settings textSettings   `json:"settings"`
	Options  map[string]any `json:"options"`
}

type textSettings struct {
	Resolution  string `json:"resolution"`
	AspectRatio string `json:"aspect_ratio"`
	Duration    int    `json:"duration"`
	MultiShot   bool   `json:"multi_shot"`
	Audio       string `json:"audio"`
}

type imageToVideoRequest struct {
	Model    string        `json:"model"`
	Contents []contentItem `json:"contents"`
	Settings imageSettings `json:"settings"`
}

type imageSettings struct {
	Resolution string  `json:"resolution"`
	Duration   int     `json:"duration"`
	Audio      *string `json:"audio,omitempty"`
}

type contentItem struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	URL  string `json:"url,omitempty"`
}

// taskEnvelope is shared by the submit answer (data is one object) and the query
// answer (data is a one-element list). tokenhub_usage is deliberately not
// decoded: this protocol bills per generated second, never on token usage.
type taskEnvelope struct {
	Code      int             `json:"code"`
	Message   string          `json:"message"`
	RequestID string          `json:"request_id"`
	Data      json.RawMessage `json:"data"`
}

type submitTask struct {
	ID         string  `json:"id"`
	Status     string  `json:"status"`
	CreateTime float64 `json:"create_time"`
	UpdateTime float64 `json:"update_time"`
}

type queryTask struct {
	ID      string       `json:"id"`
	Status  string       `json:"status"`
	Message string       `json:"message"`
	Outputs []taskOutput `json:"outputs"`
	// float64 keeps a fractional unix timestamp from failing the whole status
	// parse; the OpenAI projection truncates it back to whole seconds.
	CreateTime float64 `json:"create_time"`
	UpdateTime float64 `json:"update_time"`
}

type taskOutput struct {
	Type     string         `json:"type"`
	ID       string         `json:"id"`
	URL      string         `json:"url"`
	Duration outputDuration `json:"duration"`
}

// outputDuration accepts the string-or-number duration the provider returns.
// Written as a type rather than a per-call conversion so both response shapes
// share one tolerant decode.
type outputDuration string

func (d *outputDuration) UnmarshalJSON(data []byte) error {
	var text string
	if err := common.Unmarshal(data, &text); err == nil {
		*d = outputDuration(strings.TrimSpace(text))
		return nil
	}
	var number float64
	if err := common.Unmarshal(data, &number); err != nil {
		return fmt.Errorf("duration must be a string or a number")
	}
	*d = outputDuration(strconv.FormatFloat(number, 'f', -1, 64))
	return nil
}

// decodeTaskEnvelope normalises both documented data shapes into one task list.
func decodeTaskEnvelope(body []byte) (code int, message string, tasks []queryTask, err error) {
	var envelope taskEnvelope
	if err := common.Unmarshal(body, &envelope); err != nil {
		return 0, "", nil, err
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return envelope.Code, envelope.Message, nil, nil
	}
	var list []queryTask
	if err := common.Unmarshal(envelope.Data, &list); err == nil {
		return envelope.Code, envelope.Message, list, nil
	}
	var single submitTask
	if err := common.Unmarshal(envelope.Data, &single); err != nil {
		return 0, "", nil, fmt.Errorf("unrecognised tokenhub task payload")
	}
	if strings.TrimSpace(single.ID) == "" {
		return envelope.Code, envelope.Message, nil, nil
	}
	return envelope.Code, envelope.Message, []queryTask{{
		ID:         single.ID,
		Status:     single.Status,
		CreateTime: single.CreateTime,
		UpdateTime: single.UpdateTime,
	}}, nil
}

// videoOutputURL returns the URL of the video output only: another output type
// must never be published as the task result.
func videoOutputURL(outputs []taskOutput) string {
	for _, output := range outputs {
		if output.Type == outputTypeVideo && strings.TrimSpace(output.URL) != "" {
			return strings.TrimSpace(output.URL)
		}
	}
	return ""
}

func videoOutputDuration(outputs []taskOutput) string {
	for _, output := range outputs {
		if output.Type == outputTypeVideo {
			return strings.TrimSpace(string(output.Duration))
		}
	}
	return ""
}
