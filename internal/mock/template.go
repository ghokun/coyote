package mock

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"text/template"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/match"
	amqp "github.com/rabbitmq/amqp091-go"
)

const maxRendered = 1 << 20

var templateFuncs = template.FuncMap{
	// json encodes a value, for safely copying strings and objects into bodies.
	"json": func(v any) (string, error) {
		b, err := json.Marshal(v)
		return string(b), err
	},
}

// publishTemplate is a compiled api.Publish.
type publishTemplate struct {
	spec                                     api.Publish
	routingKey, body, correlationID, replyTo *template.Template
	headers                                  map[string]*template.Template
}

func compile(p api.Publish) (*publishTemplate, error) {
	out := &publishTemplate{spec: p, headers: map[string]*template.Template{}}
	var err error
	parse := func(name, text string) *template.Template {
		t, perr := template.New(name).Funcs(templateFuncs).Option("missingkey=error").Parse(text)
		if perr != nil && err == nil {
			err = perr
		}
		return t
	}
	out.routingKey = parse("routingKey", p.RoutingKey)
	out.body = parse("body", p.Body)
	out.correlationID = parse("correlationId", p.CorrelationID)
	out.replyTo = parse("replyTo", p.ReplyTo)
	for name, text := range p.Headers {
		out.headers[name] = parse("header "+name, text)
	}
	return out, err
}

type limited struct{ bytes.Buffer }

func (l *limited) Write(p []byte) (int, error) {
	if l.Len()+len(p) > maxRendered {
		return 0, errors.New("rendered message is larger than 1 MiB")
	}
	return l.Buffer.Write(p)
}

// templateData is what templates can refer to: .body (parsed when it is JSON),
// .exchange, .routingKey, .headers, .correlationId and .replyTo.
func templateData(d amqp.Delivery) map[string]any {
	var body any = string(d.Body)
	if v, err := match.DecodeJSON(d.Body); err == nil {
		body = v
	}
	return map[string]any{
		"body": body, "exchange": d.Exchange, "routingKey": d.RoutingKey,
		"headers": map[string]any(d.Headers), "correlationId": d.CorrelationId, "replyTo": d.ReplyTo,
	}
}

// render builds the message to publish in response to data.
func (t *publishTemplate) render(data map[string]any) (routingKey string, msg amqp.Publishing, err error) {
	exec := func(tpl *template.Template) string {
		var out limited
		if eerr := tpl.Execute(&out, data); eerr != nil && err == nil {
			err = fmt.Errorf("template: %w", eerr)
		}
		return out.String()
	}
	routingKey = exec(t.routingKey)
	msg = amqp.Publishing{
		ContentType:   t.spec.ContentType,
		Body:          []byte(exec(t.body)),
		CorrelationId: exec(t.correlationID),
		ReplyTo:       exec(t.replyTo),
		Headers:       amqp.Table{},
	}
	if t.spec.CorrelationID == "" {
		msg.CorrelationId, _ = data["correlationId"].(string)
	}
	for name, tpl := range t.headers {
		msg.Headers[name] = exec(tpl)
	}
	return routingKey, msg, err
}
