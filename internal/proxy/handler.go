// Package proxy implements the request pipeline between SDK clients and providers.
package proxy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/auth"
	"github.com/JoaoVictorVM/comporta/internal/config"
	"github.com/JoaoVictorVM/comporta/internal/keys"
	"github.com/JoaoVictorVM/comporta/internal/responsecache"
	"github.com/JoaoVictorVM/comporta/internal/runtimecontrol"
	"github.com/JoaoVictorVM/comporta/internal/telemetry"
	"github.com/JoaoVictorVM/comporta/internal/translation"
	"github.com/JoaoVictorVM/comporta/internal/useridentity"
)

// Rejection stops a request at a pipeline stage with a sanitized answer.
type Rejection struct {
	Status  int
	Code    Code
	Class   ErrorClass
	Message string
	// RetryAfter is in whole seconds and only set when an honest value exists.
	RetryAfter int64
	Limit      *LimitDetail
	// Stale asks the pipeline to prepare the request again on the configuration
	// now in force. Nothing was reserved.
	Stale bool
}

func (r *Rejection) failure() Failure {
	return Failure{Status: r.Status, Code: r.Code, Class: r.Class, Message: r.Message}
}

// RequestContent gives a stage private access to the request during the operation.
// It must not be retained after the stage returns.
type RequestContent struct {
	Document *Document
	Body     []byte
}

// Hooks are the fixed points where later stages plug into the pipeline, in the order
// they run: Prepare, BeforeSend, then ResponseBody or StreamEvent for what comes back.
// Results go to the ResultSink. A nil hook does nothing.
type Hooks struct {
	Prepare      func(ctx context.Context, envelope *Envelope, content RequestContent) *Rejection
	BeforeSend   func(ctx context.Context, envelope *Envelope, content RequestContent) *Rejection
	ResponseBody func(ctx context.Context, envelope *Envelope, body []byte) *Rejection
	StreamEvent  func(ctx context.Context, envelope *Envelope, raw []byte) *Rejection
}

func (h Hooks) responseBody(ctx context.Context, envelope *Envelope, body []byte) *Rejection {
	if h.ResponseBody == nil {
		return nil
	}
	return h.ResponseBody(ctx, envelope, body)
}

func (h Hooks) streamEvent(ctx context.Context, envelope *Envelope, raw []byte) *Rejection {
	if h.StreamEvent == nil {
		return nil
	}
	return h.StreamEvent(ctx, envelope, raw)
}

// Gate admits a request against the operator overrides and returns the ticket
// that must be released once its completion reached accounting.
type Gate interface {
	Admit(runtimecontrol.Subject) (*runtimecontrol.Ticket, error)
}

// Options configures a Handler.
type Options struct {
	Accounting Accounting
	// Gate applies pauses and deletion barriers. Without it nothing is paused.
	Gate       Gate
	Auth       *auth.HTTP
	Transports *TransportPool
	Sink       ResultSink
	Hooks      Hooks
	// Loop cuts runaway agents after BeforeSend and before accounting. Without
	// it no loop is detected.
	Loop *LoopStage
	// Sensitive inspects request text after BeforeSend and before the loop guard.
	// Without it nothing is inspected, whatever the configuration says.
	Sensitive *SensitiveStage
	// Identity pseudonymizes end users. Without it conversation requests fail: leaving
	// it out never turns pseudonymization off.
	Identity *useridentity.Service
	Logger   *slog.Logger
	// Now replaces the clock in tests.
	Now func() time.Time
	// Source supplies the configuration in force when accounting reports that a
	// reload overtook an admission. Without it such a request gets a 503.
	Source SnapshotSource
	// Cache replays exact responses for apps that enable it. It is only used
	// together with Accounting, which records the hit and ends its reservation.
	Cache *responsecache.Cache
	// Telemetry observes each request without taking part in its decisions.
	// Without it nothing is observed.
	Telemetry *telemetry.Service
}

// Handler serves the fixed routes.
type Handler struct {
	accounting Accounting
	gate       Gate
	auth       *auth.HTTP
	transports *TransportPool
	sink       ResultSink
	hooks      Hooks
	loop       *LoopStage
	sensitive  *SensitiveStage
	identity   *useridentity.Service
	logger     *slog.Logger
	now        func() time.Time
	source     SnapshotSource
	cache      *responsecache.Cache
	telemetry  *telemetry.Service
}

// NewHandler returns a Handler.
func NewHandler(options Options) *Handler {
	handler := &Handler{
		accounting: options.Accounting, gate: options.Gate, source: options.Source,
		auth: options.Auth, transports: options.Transports, sink: options.Sink,
		hooks: options.Hooks, loop: options.Loop, sensitive: options.Sensitive, identity: options.Identity, logger: options.Logger, now: options.Now,
		cache: options.Cache, telemetry: options.Telemetry,
	}
	if handler.transports == nil {
		handler.transports = NewTransportPool(nil, nil)
	}
	if handler.sink == nil {
		handler.sink = discardSink{}
	}
	if handler.logger == nil {
		handler.logger = slog.New(slog.DiscardHandler)
	}
	if handler.now == nil {
		handler.now = time.Now
	}
	return handler
}

// Close releases idle provider connections.
func (h *Handler) Close() { h.transports.Close() }

// trackedWriter records whether the response was committed, which decides how a
// later failure can still be reported.
type trackedWriter struct {
	http.ResponseWriter
	controller *http.ResponseController
	committed  bool
	// status and failure are what the gateway answered, kept for telemetry.
	status  int
	failure *Failure
	limit   *LimitDetail
}

func newTrackedWriter(w http.ResponseWriter) *trackedWriter {
	return &trackedWriter{ResponseWriter: w, controller: http.NewResponseController(w)}
}

func (w *trackedWriter) WriteHeader(status int) {
	if !w.committed {
		w.status = status
	}
	w.committed = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *trackedWriter) Write(data []byte) (int, error) {
	if !w.committed {
		w.status = http.StatusOK
	}
	w.committed = true
	return w.ResponseWriter.Write(data) // #nosec G705 -- JSON bodies built by the gateway with Content-Type application/json
}

// Unwrap lets ResponseController reach the underlying connection.
func (w *trackedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *trackedWriter) flush() error {
	if err := w.controller.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// prepareWrite renews the write deadline, so a client that stops reading cannot hold
// the goroutine, while a long stream with a live client is never cut.
func (w *trackedWriter) prepareWrite(limit time.Duration) {
	_ = w.controller.SetWriteDeadline(time.Now().Add(limit))
}

// ServeRoute authenticates and serves one request using the snapshot the caller
// captured, so that the whole operation sees one configuration generation.
func (h *Handler) ServeRoute(w http.ResponseWriter, r *http.Request, route Route, snapshot *config.Snapshot) {
	format := route.format(r)
	tracked := newTrackedWriter(w)
	op := &operation{handler: h, w: tracked, raw: w, format: format, route: route, snapshot: snapshot, admission: h.now(),
		tel: h.telemetry.Begin(snapshot, route.operation())}
	// Registered first so that it runs last, after every cleanup of finish.
	defer op.observe(r)
	defer op.finish()

	stage := op.tel.Stage(telemetry.StageAuthenticate)
	authenticated, ok := h.auth.Authorize(tracked, r, format, snapshot)
	stage.End()
	if !ok {
		op.unauthenticated = true
		return
	}
	identity, ok := auth.IdentityFrom(authenticated.Context())
	if !ok {
		WriteFailure(tracked, format, internalFailure())
		return
	}
	op.tel.Authenticated(identity.AppName())
	_, rawQuery, hasQuery := strings.Cut(r.RequestURI, "?")
	if route == RouteModels {
		serveModels(tracked, authenticated, format, snapshot, identity.AppName(), rawQuery)
		return
	}
	if hasQuery {
		WriteFailure(tracked, format, invalidRequest("this endpoint accepts no query parameters"))
		return
	}
	op.serve(authenticated)
}

// operation is one authenticated conversation request.
type operation struct {
	completion func(AttemptResult)
	handler    *Handler
	w          *trackedWriter
	raw        http.ResponseWriter
	format     auth.Format
	route      Route
	snapshot   *config.Snapshot
	admission  time.Time
	attempt    *attempt
	ticket     *runtimecontrol.Ticket
	stream     bool
	// downgraded: the policy sent the target instead of the requested model.
	downgraded bool
	// sensitive holds the reverse map of this request until the operation ends.
	sensitive *sensitiveState
	// session is the accounting of a request that may fall back to other
	// models. concluded reports that the last attempt's result went through a
	// conclusion that answers, and concludeErr whether it failed to be durable.
	session     AccountingSession
	concluded   bool
	concludeErr error
	// cache is set when the request may read and feed the response cache.
	cache *cacheState
	// terminal is the answer written by the gateway when it differs from the
	// last attempt's own, such as an exhausted chain.
	terminal *Failure
	// index is the attempt being sent; deadline, when set, is shared by every
	// attempt of a non-streaming request that may fall back.
	index    int
	deadline time.Time
	// tel observes the request; nil observes nothing.
	tel             *telemetry.Op
	unauthenticated bool
	cacheHit        bool
	fallbacks       int
	// providerBeta is set when an Anthropic client asked for a beta, which no
	// other protocol can honor.
	providerBeta bool
	// canonical is the request in canonical form, built once per preparation
	// when a candidate needs another protocol. It never outlives the request.
	canonical *translation.Request
	// translator converts the stream of the attempt being sent, when its
	// protocol differs from the client's.
	translator *translation.StreamTranslator
}

// finish publishes the attempt and keeps a panic to this request. It is the one
// place that ends an attempt, so a panic is recorded on the result before it goes
// out. The panic value may hold request content, so neither it nor the stack is
// logged.
func (o *operation) finish() {
	value := recover()
	abort := value == http.ErrAbortHandler
	if value != nil && !abort {
		abort = o.answerPanic()
	}
	// Admission is already durable. Release a buffered JSON answer before the
	// completion write, whose failure remains recoverable from that journal.
	if value == nil && o.handler.accounting != nil && !o.stream && o.w.committed && o.attempt != nil {
		if err := o.w.flush(); err != nil {
			o.attempt.clientGone()
		}
	}
	if o.attempt != nil {
		o.attempt.finish()
	}
	// The last concluded attempt becomes the terminal one, and the concurrency
	// slot of the logical request is freed, whatever ended it.
	if o.session != nil {
		o.session.Close(o.terminal)
	}
	// Still before the ticket is released: a deletion that drains this request
	// purges the cache after any publication of it.
	o.publishCapture(value != nil)
	// Whatever ended the operation, its original values stop being referenced here.
	o.sensitive.release()
	// The completion is in the accounting queue by now, which is what a deletion
	// barrier waits for.
	o.ticket.Release()
	if abort {
		panic(http.ErrAbortHandler)
	}
}

// answerPanic reports whether the only remaining answer is to abort the connection.
func (o *operation) answerPanic() bool {
	o.handler.logger.Error("request handler panicked")
	failure := internalFailure()
	if o.attempt != nil {
		o.attempt.fail(failure)
	}
	switch {
	case !o.w.committed:
		WriteFailure(o.w, o.format, failure)
		if o.attempt != nil {
			o.attempt.markClientByte(failure.Status)
		}
	case o.stream && o.translator != nil:
		_, _ = o.w.Write(o.translator.ErrorEvent(string(failure.Code), failure.Message))
		_ = o.w.flush()
	case o.stream:
		_, _ = o.w.Write(sseErrorEvent(o.format, failure))
		_ = o.w.flush()
	default:
		// A JSON response cannot take an error after it started: closing the
		// connection is what tells the client that the body is incomplete.
		return true
	}
	return false
}

func (o *operation) serve(r *http.Request) {
	listeners := o.snapshot.Listeners()
	stage := o.tel.Stage(telemetry.StageValidate)
	if failure, ok := checkRequestHeaders(r); !ok {
		stage.End()
		WriteFailure(o.w, o.format, failure)
		return
	}
	body, failure := o.readBody(r, listeners)
	if failure != nil {
		stage.End()
		if failure.Code != CodeClientDisconnected {
			WriteFailure(o.w, o.format, *failure)
		} else {
			o.w.failure = failure
		}
		return
	}
	identity, _ := auth.IdentityFrom(r.Context())
	request, failure := parseRequest(o.route, r, body, identity, o.snapshot.Generation())
	stage.End()
	if failure != nil {
		WriteFailure(o.w, o.format, *failure)
		return
	}
	envelope := request.envelope
	o.stream = envelope.Stream
	o.providerBeta = o.route == RouteMessages && len(r.Header.Values("Anthropic-Beta")) > 0
	stage = o.tel.Stage(telemetry.StageIdentity)
	failure = request.applyIdentity(o.handler.identity, o.route, o.snapshot)
	stage.End()
	if failure != nil {
		WriteFailure(o.w, o.format, *failure)
		return
	}
	if o.handler.gate != nil {
		stage := o.tel.Stage(telemetry.StagePause)
		ticket, err := o.handler.gate.Admit(runtimecontrol.Subject{App: envelope.AppName, Hash: envelope.Identity.Hash().Hex(), Anonymous: envelope.Identity.Anonymous()})
		stage.End()
		if err != nil {
			WriteFailure(o.w, o.format, gateFailure(err, envelope.AppName))
			return
		}
		o.ticket = ticket
	}

	hooks := o.handler.hooks
	if hooks.Prepare != nil {
		if rejection := hooks.Prepare(r.Context(), envelope, RequestContent{Document: request.document, Body: body}); rejection != nil {
			WriteFailure(o.w, o.format, rejection.failure())
			return
		}
	}
	plan, rejection := o.prepare(r, request, true)
	if rejection != nil {
		o.reject(rejection)
		return
	}
	// Counted once per HTTP request, before any reservation: a cut never
	// reserves budget and never reaches the provider.
	if loop := o.handler.loop; loop != nil && loop.Guard != nil && plan.request.envelope.Operation == OperationGeneration {
		stage := o.tel.Stage(telemetry.StageLoopGuard)
		rejection := o.handler.loop.evaluate(r.Context(), o.snapshot, plan.request.envelope)
		stage.End()
		if rejection != nil {
			writeRejection(o.w, o.format, rejection)
			return
		}
	}
	admission := Admission{}
	if o.handler.accounting != nil {
		stage := o.tel.Stage(telemetry.StageAdmit)
		for retry := 0; ; retry++ {
			admission, rejection = o.admit(r.Context(), plan)
			if rejection == nil {
				break
			}
			if !rejection.Stale || o.handler.source == nil || retry >= staleRetries {
				stage.End()
				writeRejection(o.w, o.format, rejection)
				return
			}
			// A reload overtook the admission and nothing was reserved: everything
			// that depends on the snapshot is prepared again from the body kept in
			// memory, under the same request ID. The loop guard already counted it.
			o.snapshot = o.handler.source.Capture()
			if plan, rejection = o.reprepare(r, body, identity, plan.request.envelope.RequestID); rejection != nil {
				stage.End()
				o.reject(rejection)
				return
			}
		}
		stage.End()
		o.completion = admission.Complete
		if conclude := admission.Conclude; conclude != nil {
			o.completion = func(result AttemptResult) { o.concludeErr, o.concluded = conclude(result), true }
		}
		if session := o.session; session != nil {
			o.completion = func(result AttemptResult) { o.concludeErr, o.concluded = session.Conclude(result), true }
		}
		applyBudgetHeaders(o.w.Header(), admission.Budget)
	}
	choice, ok := plan.selected(admission)
	if !ok {
		// The admission authorized a body this operation does not hold. It is
		// still ended through the attempt, as never sent.
		o.attempt = newAttempt(plan.request.envelope, plan.providerName, o.admission, o.handler.now, o.handler.sink, o.handler.logger)
		o.attempt.complete = o.completion
		o.attempt.result.NotSent = true
		o.attempt.tel = o.tel
		WriteFailure(o.w, o.format, internalFailure())
		return
	}
	if choice.downgraded {
		o.w.Header().Set(downgradedFromHeader, envelope.ModelRequested)
	}
	o.downgraded = choice.downgraded
	o.tel.Route(envelope.ModelRequested, choice.envelope.ModelEffective, choice.providerName, choice.envelope.Stream)
	app, _ := o.snapshot.App(choice.envelope.AppName)
	if state := o.cacheFor(r, app, choice); state != nil {
		stage := o.tel.Stage(telemetry.StageCacheLookup)
		lease := state.lookup()
		stage.End()
		if lease != nil {
			o.replay(r, choice, lease, listeners)
			return
		}
		o.cache = state
	}
	chain := o.fallbackChain(app, choice.envelope, choice.envelope.ModelEffective)
	// Later attempts need their own durable reservation, which only a session
	// provides; without accounting there is nothing to reserve.
	if len(chain) == 0 || (o.handler.accounting != nil && o.session == nil) {
		o.send(r, choice, listeners, false)
		return
	}
	o.fallback(r, plan, app, choice, chain, listeners)
}

// fallback sends the request to one model at a time until one answers, a
// failure is not eligible, the chain ends, the shared deadline passes or the
// client leaves. A failure is only held while nothing was written to the
// client; once anything is committed, no other model is tried.
func (o *operation) fallback(r *http.Request, plan *preparation, app config.App, current chosen, chain []string, listeners config.Listeners) {
	if !current.envelope.Stream {
		o.deadline = fallbackDeadlineAt(o.admission, listeners.NonStreamingTimeout)
	}
	sent := map[string]bool{}
	considered := map[string]bool{}
	var failed []failedSend
	var transitions []transition
	for index := 1; ; index++ {
		o.index = index
		model := current.envelope.ModelEffective
		sent[model] = true
		held := o.send(r, current, listeners, true)
		if held == nil {
			return
		}
		// Only a first attempt that succeeds is stored: a later model never
		// answers under the key of the one that failed.
		o.cache.abort()
		o.cache = nil
		cause, eligible := fallbackCause(o.attempt.result)
		if !eligible {
			held.write(o.w, o.format, o.attempt)
			return
		}
		// Entries that cannot represent the request are recorded and passed
		// over here; they never count as sends.
		next := ""
		if index < maxAttempts && r.Context().Err() == nil {
			candidate, rejection := o.nextCandidate(r.Context(), plan, app, chain, sent, considered)
			if rejection != nil {
				if rejection.Code == CodeClientDisconnected {
					o.attempt.clientGone()
					return
				}
				o.answerTerminal(rejection.failure(), held.writeLimit, true)
				return
			}
			next = candidate
		}
		if next == "" && len(transitions) == 0 && r.Context().Err() == nil {
			held.write(o.w, o.format, o.attempt)
			return
		}
		if r.Context().Err() != nil {
			o.attempt.clientGone()
			return
		}
		failed = append(failed, failedSend{model: model, cause: cause})
		if !o.deadline.IsZero() && !o.handler.now().Before(o.deadline) {
			o.answerTerminal(fallbackDeadline(o.deadline.Sub(o.admission), failed), held.writeLimit, true)
			return
		}
		if next == "" || index >= maxAttempts {
			o.answerTerminal(fallbackExhausted(failed), held.writeLimit, true)
			return
		}
		// The failed attempt's result is made durable and settled before anything
		// else is reserved or sent.
		o.attempt.finish()
		if o.concludeErr != nil {
			o.answerTerminal(Failure{http.StatusServiceUnavailable, CodeUsageStorageUnavailable, ClassInternal, "usage storage unavailable"}, held.writeLimit, false)
			return
		}
		considered[next] = true
		stage := o.tel.StageAttempt(telemetry.StageFallback, index+1)
		choice, rejection := o.continueWith(r, plan, app, next, model, cause, sent)
		stage.End()
		if rejection != nil {
			failure := rejection.failure()
			o.terminal = &failure
			o.reject(rejection)
			return
		}
		transitions = append(transitions, transition{from: model, to: choice.envelope.ModelEffective, cause: cause})
		o.fallbacks++
		o.tel.Fallback(cause)
		o.tel.Route(choice.envelope.ModelRequested, choice.envelope.ModelEffective, choice.providerName, choice.envelope.Stream)
		if value, ok := fallbackHeaderValue(transitions); ok {
			o.w.Header().Set(fallbackHeader, value)
		}
		if choice.downgraded && o.w.Header().Get(downgradedFromHeader) == "" {
			o.w.Header().Set(downgradedFromHeader, next)
		}
		o.downgraded = choice.downgraded
		current = choice
	}
}

// answerTerminal writes an answer of the gateway itself. attached is false
// when the last attempt already ended, so the answer belongs to the request
// alone.
func (o *operation) answerTerminal(failure Failure, writeLimit time.Duration, attached bool) {
	o.terminal = &failure
	o.w.prepareWrite(writeLimit)
	WriteFailure(o.w, o.format, failure)
	if attached {
		o.attempt.markClientByte(failure.Status)
	}
}

// continueWith prepares the next model from the request already capped,
// pseudonymized and inspected, and admits it with its own quote. The policy
// applies to it as to any attempt, but never sends a model that already failed.
func (o *operation) continueWith(r *http.Request, plan *preparation, app config.App, model, from, cause string, sent map[string]bool) (chosen, *Rejection) {
	request, err := plan.request.withModel(model)
	if err != nil {
		return chosen{}, asRejection(internalFailure())
	}
	name, provider, failure := o.resolveProvider(model)
	if failure != nil {
		return chosen{}, asRejection(*failure)
	}
	body, translated, rejection := o.render(request, provider)
	if rejection != nil {
		return chosen{}, rejection
	}
	out := chosen{request: request, envelope: request.envelope, body: body, providerName: name, provider: provider, translated: translated}
	if o.session == nil {
		return out, nil
	}
	candidates := []Candidate{{ID: CandidateOriginal, Model: model, ProviderName: name, Provider: provider, BodySizeEffective: request.envelope.BodySizeEffective}}
	var target *target
	if _, policy := o.handler.accounting.(PolicyAccounting); policy {
		if target = o.policyTarget(plan.request, app, model, sent); target != nil {
			c := Candidate{ID: CandidateDowngrade, Model: target.model, ProviderName: target.providerName, Provider: target.provider, Unavailable: target.unavailable}
			if target.request != nil {
				c.BodySizeEffective = target.request.envelope.BodySizeEffective
			}
			candidates = append(candidates, c)
		}
	}
	admission, rejection := o.session.Continue(r.Context(), request.envelope, candidates, from, cause)
	if rejection != nil {
		return chosen{}, rejection
	}
	applyBudgetHeaders(o.w.Header(), admission.Budget)
	if admission.Selected != CandidateDowngrade {
		return out, nil
	}
	if target == nil || target.request == nil {
		return chosen{}, asRejection(internalFailure())
	}
	return chosen{request: target.request, envelope: target.request.envelope, body: target.effective, providerName: target.providerName, provider: target.provider, downgraded: true, translated: target.translated}, nil
}

// reject answers a refusal unless the client already left.
func (o *operation) reject(rejection *Rejection) {
	if rejection.Code != CodeClientDisconnected {
		writeRejection(o.w, o.format, rejection)
	}
}

// prepare runs every stage that depends on the snapshot. first is false when a
// reload restarted the admission: the client hooks do not run twice.
func (o *operation) prepare(r *http.Request, request *prepared, first bool) (*preparation, *Rejection) {
	envelope := request.envelope
	o.canonical = nil
	app, ok := o.snapshot.App(envelope.AppName)
	if !ok {
		return nil, asRejection(internalFailure())
	}
	stage := o.tel.Stage(telemetry.StageRoute)
	providerName, provider, failure := o.resolveProvider(envelope.ModelEffective)
	if failure != nil {
		stage.End()
		return nil, asRejection(*failure)
	}
	// Checked on the model the client asked for, before any switch: a downgrade
	// never turns a forbidden model into an allowed one.
	if !slices.Contains(app.AllowedModels, envelope.ModelRequested) {
		stage.End()
		return nil, modelNotAllowed(envelope.ModelRequested, envelope.AppName)
	}
	o.tel.Route(envelope.ModelRequested, envelope.ModelEffective, providerName, envelope.Stream)
	stage.End()
	if o.handler.accounting != nil {
		if err := request.capOutput(app.MaxTokens); err != nil {
			return nil, asRejection(internalFailure())
		}
	}
	effective := request.effectiveBody()
	if hooks := o.handler.hooks; first && hooks.BeforeSend != nil {
		if rejection := hooks.BeforeSend(r.Context(), envelope, RequestContent{Document: request.document, Body: effective}); rejection != nil {
			return nil, asRejection(rejection.failure())
		}
	}
	// The inspection sees the body BeforeSend saw and its patches reach both the
	// loop signature's request hash and the reservation estimate. The target is
	// built afterwards, so it carries the same sanitized content.
	var inspection *telemetry.StageSpan
	if o.handler.sensitive != nil && o.handler.sensitive.Scanner != nil {
		inspection = o.tel.Stage(telemetry.StageSensitive)
	}
	state, rejection := o.handler.sensitive.inspect(r.Context(), o.snapshot, request, o.w, o.handler.logger, o.handler.now)
	inspection.End()
	o.sensitive = state
	if rejection != nil {
		return nil, rejection
	}
	if state != nil {
		effective = request.effectiveBody()
	}
	plan := &preparation{request: request, effective: effective, providerName: providerName, provider: provider}
	if plan, rejection = o.translatePlan(r.Context(), plan, app); rejection != nil {
		return nil, rejection
	}
	if _, policy := o.handler.accounting.(PolicyAccounting); policy {
		plan.target = o.downgradeTarget(plan.request, app)
	}
	return plan, nil
}

// reprepare rebuilds the request from the original body on the current
// snapshot. Identity is resolved again because the app's rules may have changed.
func (o *operation) reprepare(r *http.Request, body []byte, identity keys.Identity, requestID string) (*preparation, *Rejection) {
	o.sensitive.release()
	o.sensitive = nil
	request, failure := parseRequest(o.route, r, body, identity, o.snapshot.Generation())
	if failure != nil {
		return nil, asRejection(*failure)
	}
	request.envelope.RequestID = requestID
	if failure := request.applyIdentity(o.handler.identity, o.route, o.snapshot); failure != nil {
		return nil, asRejection(*failure)
	}
	return o.prepare(r, request, false)
}

func (o *operation) admit(ctx context.Context, plan *preparation) (Admission, *Rejection) {
	if sessions, ok := o.handler.accounting.(SessionAccounting); ok && o.mayFallBack(plan) {
		session, admission, rejection := sessions.AdmitSession(ctx, o.snapshot, plan.request.envelope, plan.candidates())
		o.session = session
		return admission, rejection
	}
	if policy, ok := o.handler.accounting.(PolicyAccounting); ok {
		return policy.AdmitCandidates(ctx, o.snapshot, plan.request.envelope, plan.candidates())
	}
	return o.handler.accounting.Admit(ctx, o.snapshot, plan.request.envelope, plan.providerName, plan.provider)
}

// mayFallBack reports whether any model this request could be sent to has a
// later eligible model. Requests that never fall back keep the plain admission.
func (o *operation) mayFallBack(plan *preparation) bool {
	envelope := plan.request.envelope
	app, ok := o.snapshot.App(envelope.AppName)
	if !ok {
		return false
	}
	if len(o.fallbackChain(app, envelope, envelope.ModelEffective)) > 0 {
		return true
	}
	return plan.target != nil && plan.target.request != nil && len(o.fallbackChain(app, envelope, plan.target.model)) > 0
}

// readBody applies the size limit and the same total deadline as the rest of the
// operation, so a client sending slowly cannot hold a request past it.
func (o *operation) readBody(r *http.Request, listeners config.Listeners) ([]byte, *Failure) {
	limit := listeners.MaxBodyBytes
	if r.ContentLength > limit {
		failure := tooLarge(limit)
		return nil, &failure
	}
	_ = o.w.controller.SetReadDeadline(o.admission.Add(listeners.NonStreamingTimeout))
	body, err := io.ReadAll(http.MaxBytesReader(o.raw, r.Body, limit))
	// From here on, reads only watch for the client leaving, which must not expire.
	_ = o.w.controller.SetReadDeadline(time.Time{})
	if err == nil {
		return body, nil
	}
	// The rest of the body will never be read. Without this, net/http would try to
	// consume it before answering and wait on the same stalled client.
	o.w.Header().Set("Connection", "close")
	var tooBig *http.MaxBytesError
	var timeout net.Error
	var failure Failure
	switch {
	case errors.As(err, &tooBig):
		failure = tooLarge(limit)
	case errors.As(err, &timeout) && timeout.Timeout():
		failure = Failure{http.StatusGatewayTimeout, CodeProviderTimeout, ClassTimeout, "request deadline exceeded while reading the body"}
	case r.Context().Err() != nil:
		failure = Failure{Code: CodeClientDisconnected, Class: ClassClientCancel}
	default:
		failure = invalidRequest("request body could not be read")
	}
	return nil, &failure
}

// resolveProvider finds the destination from the configuration alone. Nothing the
// client sends other than the model name influences it.
func (o *operation) resolveProvider(model string) (string, config.Provider, *Failure) {
	name, ok := o.snapshot.ProviderForModel(model)
	if !ok {
		failure := Failure{http.StatusBadRequest, CodeModelUnknown, ClassInvalidRequest, "model is not declared by any provider"}
		return "", config.Provider{}, &failure
	}
	provider, ok := o.snapshot.Provider(name)
	if !ok {
		failure := internalFailure()
		return "", config.Provider{}, &failure
	}
	// Conversations are translated between formats; the advisory token count
	// keeps its native path only.
	if o.route == RouteCountTokens && provider.APIFormat != providerFormat(o.format) {
		failure := Failure{http.StatusBadRequest, CodeProviderFormatMismatch, ClassInvalidRequest,
			"model belongs to a provider with a different API format than this endpoint"}
		return "", config.Provider{}, &failure
	}
	return name, provider, nil
}

// send makes one attempt. With hold, a failure before anything reached the
// client is returned instead of written, for the operation to decide on.
func (o *operation) send(r *http.Request, choice chosen, listeners config.Listeners, hold bool) *heldFailure {
	envelope, name, provider, body := choice.envelope, choice.providerName, choice.provider, choice.body
	handler := o.handler
	o.attempt = newAttempt(envelope, name, o.admission, handler.now, handler.sink, handler.logger)
	o.attempt.result.AttemptIndex = max(o.index, 1)
	o.attempt.complete = o.completion
	o.attempt.result.NotSent = true
	o.attempt.tel = o.tel
	deliver := o.tel.StageAttempt(telemetry.StageDeliver, o.index)
	defer deliver.End()

	ctx := r.Context()
	var cancelDeadline context.CancelFunc = func() {}
	idle := listeners.StreamingIdleTimeout
	if !envelope.Stream {
		deadline := o.admission.Add(listeners.NonStreamingTimeout)
		if !o.deadline.IsZero() {
			deadline = o.deadline
		}
		ctx, cancelDeadline = context.WithDeadline(ctx, deadline)
		idle = time.Until(deadline)
	}
	defer cancelDeadline()
	upstreamCtx, cancelCause := context.WithCancelCause(ctx)
	defer cancelCause(nil)

	current := &call{
		handler: handler, w: o.w, format: o.format, envelope: envelope, attempt: o.attempt,
		provider: name, clientCtx: r.Context(), upstreamCtx: upstreamCtx, cancelCause: cancelCause, writeLimit: idle,
		restore: o.sensitive.restoring(), hold: hold,
		upstream: authFormat(provider.APIFormat), client: o.route.wire(), target: providerWire(provider.APIFormat), translated: choice.translated,
	}
	o.translator = nil
	if o.index <= 1 {
		current.cache = o.cache
	}

	path := o.route.path()
	if choice.translated {
		path = translation.UpstreamPath(current.target)
	}
	target, err := upstreamURL(provider.BaseURL, path)
	if err != nil {
		current.failBeforeCommit(internalFailure(), "")
		return current.held
	}
	secret, hasSecret := o.snapshot.ProviderAPIKey(name)
	var connected atomic.Bool
	traced := httptrace.WithClientTrace(upstreamCtx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	headers := upstreamHeaders{format: current.upstream, translated: choice.translated, anthropicVersion: provider.AnthropicVersion}
	request, err := newUpstreamRequest(traced, target, r.Header, headers, secret, hasSecret, envelope.Stream, body)
	if err != nil {
		current.failBeforeCommit(internalFailure(), "")
		return current.held
	}
	transport, release := handler.transports.acquire(o.snapshot, name, provider)
	defer release()

	o.attempt.result.NotSent = false
	o.attempt.trace = o.tel.StartAttempt(envelope.RequestID, o.attempt.result.AttemptIndex, name, envelope.ModelEffective)
	response, err := transport.RoundTrip(request)
	if err != nil {
		if r.Context().Err() != nil {
			o.attempt.clientGone()
			return nil
		}
		failure := classifyTransportError(err, connected.Load(), name)
		if o.downgraded && failure.Code == CodeProviderTimeout {
			// On the downgrade path an unanswered target is reported to the client as
			// unreachable; the recorded result keeps the timeout as the cause.
			o.attempt.fail(failure)
			failure = Failure{http.StatusBadGateway, CodeProviderUnreachable, ClassConnection, "provider " + name + " is unreachable"}
		}
		current.failBeforeCommit(failure, "")
		return current.held
	}
	defer func() { _ = response.Body.Close() }()
	o.attempt.markUpstreamHeaders(response.StatusCode)

	switch {
	case response.StatusCode < 200 || response.StatusCode >= 300:
		current.serveUpstreamError(response)
	case envelope.Stream:
		if choice.translated {
			current.translator, err = translation.NewStreamTranslator(current.target, current.client, translation.StreamOptions{
				Model: envelope.ModelEffective, IncludeUsage: envelope.ClientAskedUsage, Now: handler.now(), MaxOutputBytes: maxResponseBytes})
			if err != nil {
				current.failBeforeCommit(internalFailure(), "")
				return current.held
			}
			o.translator = current.translator
		}
		current.serveStream(response)
	default:
		current.serveNormal(response)
	}
	if !current.attempt.result.Committed && r.Context().Err() != nil {
		o.attempt.clientGone()
		return nil
	}
	return current.held
}
