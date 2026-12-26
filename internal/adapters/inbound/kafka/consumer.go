package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	ce "github.com/cloudevents/sdk-go/v2/event"
	kafkago "github.com/segmentio/kafka-go"

	"github.com/claudioed/outbound-shipping/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/outbound-shipping/internal/application/errdesc"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
)

// errBadPayload marks a CloudEvent whose `data` cannot be decoded: a
// deterministic problem, never retried.
var errBadPayload = errors.New("malformed event payload")

// errPoison marks a message a DeadLetterInvalid consumer can never apply
// (malformed payload, missing required field): the run loop dead-letters it at
// once, without retrying, and commits past it.
var errPoison = errors.New("poison message")

// HandlerFunc applies one decoded CloudEvent. nil means done (or deterministic
// and skippable); a non-nil error is transient unless it wraps errBadPayload or
// usecases.ErrInvalidEvent.
type HandlerFunc func(ctx context.Context, e ce.Event) error

// Consumer is one consumer: it reads Topic under a stable consumer group and
// dispatches each message on the FULL CloudEvents `type` to its handler. Types
// it has no handler for are ignored.
type Consumer struct {
	Name  string
	Topic string
	// Reader, when set, is used as-is (unit tests inject one); nil means Run
	// builds the real reader, after the topic wait (ADR 0017).
	Reader   Reader
	Handlers map[string]HandlerFunc
	Logger   *slog.Logger
	Retry    RetryPolicy

	// DLQ is the dead-letter writer (topic Topic + DLQSuffix): a transient
	// failure is retried maxHandlerAttempts times before the message is
	// published there instead of blocking the partition forever.
	DLQ DeadLetterWriter

	// DeadLetterInvalid, with a DLQ, dead-letters a CloudEvent of a handled
	// type whose payload can never be applied at once instead of skipping it.
	// Not-a-CloudEvent and unknown types are still skipped.
	DeadLetterInvalid bool

	sleep sleepFunc // test hook; nil => real, ctx-cancellable sleep

	lazy lazyReader // builds the real reader after the wait
	wait topicWait  // ADR 0017: no group join before the topic exists
}

// newConsumer builds a Consumer reading topic from brokers under groupID (from
// an environment variable at the composition root, never a literal).
// Nothing dials Kafka and no group joins here: the reader is built by Run once
// the topic exists (ADR 0017); the writer does not dial either.
func newConsumer(name string, brokers []string, topic, groupID string, handlers map[string]HandlerFunc, logger *slog.Logger) *Consumer {
	cfg := readerConfig(brokers, topic, groupID)
	// kafka-go retries a failing group join or an unreachable broker silently
	// unless it is given an ErrorLogger: surface every such failure as an
	// ERROR log line, so the retry is visible. A topic that does not exist yet
	// is NOT retried by kafka-go (the group would join against nothing): Run
	// waits for it first (ADR 0017); the service never creates it.
	cfg.ErrorLogger = readerErrorLogger(defaultLogger(logger), name, topic)
	return &Consumer{
		Name:              name,
		Topic:             topic,
		lazy:              lazyReader{cfg: cfg},
		wait:              newTopicWait(brokers, []string{topic}, logger),
		Handlers:          handlers,
		Logger:            defaultLogger(logger),
		DLQ:               newDLQWriter(brokers),
		DeadLetterInvalid: true,
	}
}

// reader returns the reader in use: the injected one, else the one Run built
// (nil before Run).
func (c *Consumer) reader() Reader {
	if c.Reader != nil {
		return c.Reader
	}
	return c.lazy.get()
}

// Run first waits for the topic to exist (ADR 0017) and only then builds the
// reader and joins the group; a cancellation during the wait returns the
// context error, like a cancellation of the loop. It consumes until ctx is
// cancelled or the reader fails. A message's offset is committed only after
// HandleMessage returned nil; a transient failure retries the SAME message
// with capped exponential backoff, up to maxHandlerAttempts, then
// dead-letters it.
func (c *Consumer) Run(ctx context.Context) error {
	if err := c.wait.await(ctx); err != nil {
		return err
	}
	reader := c.Reader
	if reader == nil {
		reader = c.lazy.open()
	}
	loop := consumeLoop{
		reader: reader,
		handle: func(ctx context.Context, msg kafkago.Message) error { return c.HandleMessage(ctx, msg.Value) },
		logger: defaultLogger(c.Logger),
		name:   c.Name,
		retry:  c.Retry,
		sleep:  c.sleep,
	}
	if c.DLQ != nil {
		loop.maxAttempts = maxHandlerAttempts
		loop.deadLetter = func(ctx context.Context, msg kafkago.Message, cause error) error {
			return publishDeadLetter(ctx, c.DLQ, c.Topic+DLQSuffix, msg, cause)
		}
	}
	return loop.run(ctx)
}

// Close releases the reader (the injected one, or the one Run built; none
// before Run is a no-op) and the dead-letter writer.
func (c *Consumer) Close() error {
	var err error
	if r := c.reader(); r != nil {
		err = r.Close()
	}
	if c.DLQ != nil {
		err = errors.Join(err, c.DLQ.Close())
	}
	return err
}

// HandleMessage decodes one CloudEvents 1.0 message and dispatches it. It
// returns nil for everything deterministic (logged at WARN: not a valid
// CloudEvent, a payload the use case refuses; silently: a type this consumer
// does not act on) and a non-nil error ONLY for a transient failure, after the
// unit of work rolled back, or errPoison for a payload a DeadLetterInvalid
// consumer dead-letters.
func (c *Consumer) HandleMessage(ctx context.Context, value []byte) error {
	logger := defaultLogger(c.Logger)
	e, err := cloudevents.Decode(value)
	if err != nil {
		logger.WarnContext(ctx, "skipping a message that is not a valid CloudEvent", "consumer", c.Name, "topic", c.Topic, "error", cloudevents.ErrNotCloudEvent.Error())
		return nil
	}
	handle, ok := c.Handlers[e.Type()]
	if !ok {
		return nil
	}
	err = handle(ctx, e)
	if !errors.Is(err, errBadPayload) && !errors.Is(err, usecases.ErrInvalidEvent) {
		return err
	}
	if c.DeadLetterInvalid && c.DLQ != nil {
		logger.WarnContext(ctx, "dead-lettering an event that can never be applied", "consumer", c.Name, "type", sanitizeLog(e.Type()), "event_id", sanitizeLog(e.ID()), "error", describeErr(err))
		return fmt.Errorf("%w: %w", errPoison, err)
	}
	logger.WarnContext(ctx, "skipping an event that can never be applied", "consumer", c.Name, "type", sanitizeLog(e.Type()), "event_id", sanitizeLog(e.ID()), "error", describeErr(err))
	return nil
}

// decodeData decodes e's JSON `data` into a T.
func decodeData[T any](e ce.Event) (T, error) {
	var v T
	if err := e.DataAs(&v); err != nil {
		// The SDK's error quotes the whole payload: never wrap it.
		return v, fmt.Errorf("%w: %s", errBadPayload, decodeReason[T](e.Data()))
	}
	return v, nil
}

// decodeReason says why data does not decode into a T, naming only the field
// and the JSON kind.
func decodeReason[T any](data []byte) string {
	var v T
	err := json.Unmarshal(data, &v)
	var typeErr *json.UnmarshalTypeError
	var syntaxErr *json.SyntaxError
	if errors.As(err, &typeErr) || errors.As(err, &syntaxErr) {
		return errdesc.Describe(err)
	}
	return "data does not match the event schema"
}

// logOutcome records what a consumer use case did.
func logOutcome(ctx context.Context, logger *slog.Logger, e ce.Event, outcome usecases.Outcome) {
	logger.InfoContext(ctx, "event processed", "type", sanitizeLog(e.Type()), "event_id", sanitizeLog(e.ID()), "subject", sanitizeLog(e.Subject()), "outcome", sanitizeLog(string(outcome)))
}

// apply is the tail every handler shares: it runs the use case on the decoded
// payload and logs the outcome when it succeeded.
func apply(ctx context.Context, logger *slog.Logger, e ce.Event, run func() (usecases.Outcome, error)) error {
	outcome, err := run()
	if err != nil {
		return err
	}
	logOutcome(ctx, logger, e, outcome)
	return nil
}
