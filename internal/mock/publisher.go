package mock

import (
	"context"
	"crypto/tls"
	"errors"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// publisher sends rule actions. It is used by one goroutine at a time.
type publisher interface {
	// publish reports routed=false when no queue was bound for the message.
	publish(ctx context.Context, exchange, routingKey string, msg amqp.Publishing) (routed bool, err error)
	close()
}

// amqpPublisher connects on first use and again after any failure.
type amqpPublisher struct {
	broker  Broker
	conn    *amqp.Connection
	ch      *amqp.Channel
	returns chan amqp.Return
}

func newAMQPPublisher(b Broker) publisher { return &amqpPublisher{broker: b} }

func (p *amqpPublisher) open() error {
	if p.ch != nil && !p.ch.IsClosed() {
		return nil
	}
	p.close()
	conn, err := amqp.DialTLS(p.broker.URL, &tls.Config{InsecureSkipVerify: p.broker.Insecure})
	if err != nil {
		return err
	}
	ch, err := conn.Channel()
	if err == nil {
		err = ch.Confirm(false)
	}
	if err != nil {
		_ = conn.Close()
		return err
	}
	p.conn, p.ch = conn, ch
	p.returns = ch.NotifyReturn(make(chan amqp.Return, 1))
	return nil
}

func (p *amqpPublisher) publish(ctx context.Context, exchange, routingKey string, msg amqp.Publishing) (bool, error) {
	if err := p.open(); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	confirm, err := p.ch.PublishWithDeferredConfirmWithContext(ctx, exchange, routingKey, true, false, msg)
	if err != nil {
		p.close()
		return false, err
	}
	acked, err := confirm.WaitContext(ctx)
	if err == nil && !acked {
		// A closed channel (e.g. unknown exchange) also nacks.
		err = errors.New("the broker did not accept the message (does the exchange exist?)")
	}
	if err != nil {
		p.close()
		return false, err
	}
	// The broker sends basic.return before the ack of an unroutable message.
	select {
	case <-p.returns:
		return false, nil
	default:
		return true, nil
	}
}

func (p *amqpPublisher) close() {
	if p.conn != nil {
		_ = p.conn.Close()
	}
	p.conn, p.ch = nil, nil
}
