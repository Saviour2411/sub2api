//go:build unit

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "modernc.org/sqlite"
)

const paymentOrderLifecycleEasyPayEncryptionKey = "0123456789abcdef0123456789abcdef"

type paymentOrderLifecycleQueryProvider struct {
	key               string
	lastQueryTradeNo  string
	lastCancelTradeNo string
	queryCalls        int
	cancelCalls       int
	responses         []*payment.QueryOrderResponse
	resp              *payment.QueryOrderResponse
	queryErr          error
}

type paymentOrderLifecycleRedeemRepo struct {
	client      *dbent.Client
	codesByCode map[string]*RedeemCode
	useCalls    []struct {
		id     int64
		userID int64
	}
}

type paymentOrderLifecycleOrderOptions struct {
	outTradeNo       string
	paymentType      string
	providerKey      string
	providerInstance string
	status           string
	createdAt        time.Time
	expiresAt        time.Time
	initialized      bool
	amount           float64
}

func (p *paymentOrderLifecycleQueryProvider) Name() string {
	return "payment-order-lifecycle-query-provider"
}

func (p *paymentOrderLifecycleQueryProvider) ProviderKey() string {
	if p.key != "" {
		return p.key
	}
	return payment.TypeAlipay
}

func (p *paymentOrderLifecycleQueryProvider) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{p.ProviderKey()}
}

func (p *paymentOrderLifecycleQueryProvider) CreatePayment(context.Context, payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	panic("unexpected call")
}

func (p *paymentOrderLifecycleQueryProvider) QueryOrder(_ context.Context, tradeNo string) (*payment.QueryOrderResponse, error) {
	p.lastQueryTradeNo = tradeNo
	p.queryCalls++
	if p.queryErr != nil {
		return nil, p.queryErr
	}
	if len(p.responses) > 0 {
		resp := p.responses[0]
		if len(p.responses) > 1 {
			p.responses = p.responses[1:]
		}
		return resp, nil
	}
	return p.resp, nil
}

func (p *paymentOrderLifecycleQueryProvider) VerifyNotification(context.Context, string, map[string]string) (*payment.PaymentNotification, error) {
	panic("unexpected call")
}

func (p *paymentOrderLifecycleQueryProvider) Refund(context.Context, payment.RefundRequest) (*payment.RefundResponse, error) {
	panic("unexpected call")
}

func (p *paymentOrderLifecycleQueryProvider) CancelPayment(_ context.Context, tradeNo string) error {
	p.lastCancelTradeNo = tradeNo
	p.cancelCalls++
	return nil
}

func (r *paymentOrderLifecycleRedeemRepo) Create(context.Context, *RedeemCode) error {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) CreateBatch(context.Context, []RedeemCode) error {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) GetByID(_ context.Context, id int64) (*RedeemCode, error) {
	for _, code := range r.codesByCode {
		if code.ID != id {
			continue
		}
		cloned := *code
		return &cloned, nil
	}
	return nil, ErrRedeemCodeNotFound
}

func (r *paymentOrderLifecycleRedeemRepo) GetByCode(_ context.Context, code string) (*RedeemCode, error) {
	redeemCode, ok := r.codesByCode[code]
	if !ok {
		return nil, ErrRedeemCodeNotFound
	}
	cloned := *redeemCode
	return &cloned, nil
}

func (r *paymentOrderLifecycleRedeemRepo) Update(context.Context, *RedeemCode) error {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) BatchUpdate(context.Context, []int64, RedeemCodeBatchUpdateFields) (int64, error) {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) Delete(context.Context, int64) error {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) Use(ctx context.Context, id, userID int64) error {
	for code, redeemCode := range r.codesByCode {
		if redeemCode.ID != id {
			continue
		}
		now := time.Now().UTC()
		redeemCode.Status = StatusUsed
		redeemCode.UsedBy = &userID
		redeemCode.UsedAt = &now
		r.codesByCode[code] = redeemCode
		if r.client != nil {
			_, err := r.client.ExecContext(ctx, `
INSERT INTO redeem_code_usages (redeem_code_id, user_id, type, value, used_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (redeem_code_id, user_id) DO NOTHING
`, id, userID, redeemCode.Type, redeemCode.Value, now)
			if err != nil {
				return err
			}
			_, err = r.client.ExecContext(ctx, `UPDATE redeem_codes SET used_count = used_count + 1, used_by = $2, used_at = $3, status = $4 WHERE id = $1`, id, userID, now, StatusUsed)
			if err != nil {
				return err
			}
		}
		r.useCalls = append(r.useCalls, struct {
			id     int64
			userID int64
		}{id: id, userID: userID})
		return nil
	}
	return ErrRedeemCodeNotFound
}

func (r *paymentOrderLifecycleRedeemRepo) List(context.Context, pagination.PaginationParams) ([]RedeemCode, *pagination.PaginationResult, error) {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) ListWithFilters(context.Context, pagination.PaginationParams, string, string, string) ([]RedeemCode, *pagination.PaginationResult, error) {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) ListByUser(context.Context, int64, int) ([]RedeemCode, error) {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) ListByUserPaginated(context.Context, int64, pagination.PaginationParams, string) ([]RedeemCode, *pagination.PaginationResult, error) {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) SumPositiveBalanceByUser(context.Context, int64) (float64, error) {
	panic("unexpected call")
}

func TestVerifyOrderByOutTradeNoBackfillsTradeNoFromPaidQuery(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := client.User.Create().
		SetEmail("checkpaid@example.com").
		SetPasswordHash("hash").
		SetUsername("checkpaid-user").
		Save(ctx)
	require.NoError(t, err)

	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(88).
		SetPayAmount(88).
		SetFeeRate(0).
		SetRechargeCode("CHECKPAID-UPSTREAM-TRADE-NO").
		SetOutTradeNo("sub2_checkpaid_trade_no_missing").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusPending).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	userRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:       user.ID,
			Email:    user.Email,
			Username: user.Username,
			Balance:  0,
		},
	}
	userRepo.updateBalanceFn = func(ctx context.Context, id int64, amount float64) error {
		require.Equal(t, user.ID, id)
		if userRepo.getByIDUser != nil {
			userRepo.getByIDUser.Balance += amount
		}
		return nil
	}
	redeemRepo := createPaymentOrderLifecycleRedeemRepo(t, ctx, client, order.RechargeCode, order.Amount)
	redeemService := NewRedeemService(
		redeemRepo,
		userRepo,
		nil,
		nil,
		nil,
		client,
		nil,
		nil,
	)
	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		resp: &payment.QueryOrderResponse{
			TradeNo: "upstream-trade-123",
			Status:  payment.ProviderStatusPaid,
			Amount:  88,
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	got, err := svc.VerifyOrderByOutTradeNo(ctx, order.OutTradeNo, user.ID)
	require.NoError(t, err)
	require.Equal(t, order.OutTradeNo, provider.lastQueryTradeNo)
	require.Equal(t, OrderStatusCompleted, got.Status)
	require.Equal(t, "upstream-trade-123", got.PaymentTradeNo)

	reloaded, err := client.PaymentOrder.Get(ctx, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)
	require.Equal(t, "upstream-trade-123", reloaded.PaymentTradeNo)

	require.Equal(t, 88.0, userRepo.getByIDUser.Balance)
	requirePaymentOrderLifecycleRedeemUsed(t, ctx, client, order.RechargeCode, user.ID)
}

func TestVerifyOrderByOutTradeNoRetriesZeroAmountPaidQueryOnce(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := client.User.Create().
		SetEmail("checkpaid-retry@example.com").
		SetPasswordHash("hash").
		SetUsername("checkpaid-retry-user").
		Save(ctx)
	require.NoError(t, err)

	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(88).
		SetPayAmount(88).
		SetFeeRate(0).
		SetRechargeCode("CHECKPAID-UPSTREAM-RETRY").
		SetOutTradeNo("sub2_checkpaid_retry_zero_amount").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusPending).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	userRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:       user.ID,
			Email:    user.Email,
			Username: user.Username,
			Balance:  0,
		},
	}
	userRepo.updateBalanceFn = func(ctx context.Context, id int64, amount float64) error {
		require.Equal(t, user.ID, id)
		if userRepo.getByIDUser != nil {
			userRepo.getByIDUser.Balance += amount
		}
		return nil
	}
	redeemRepo := createPaymentOrderLifecycleRedeemRepo(t, ctx, client, order.RechargeCode, order.Amount)
	redeemService := NewRedeemService(
		redeemRepo,
		userRepo,
		nil,
		nil,
		nil,
		client,
		nil,
		nil,
	)
	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		responses: []*payment.QueryOrderResponse{
			{
				TradeNo: "upstream-trade-zero",
				Status:  payment.ProviderStatusPaid,
				Amount:  0,
			},
			{
				TradeNo: "upstream-trade-retry",
				Status:  payment.ProviderStatusPaid,
				Amount:  88,
			},
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	got, err := svc.VerifyOrderByOutTradeNo(ctx, order.OutTradeNo, user.ID)
	require.NoError(t, err)
	require.Equal(t, 2, provider.queryCalls)
	require.Equal(t, OrderStatusCompleted, got.Status)
	require.Equal(t, "upstream-trade-retry", got.PaymentTradeNo)
}

func TestVerifyOrderByOutTradeNoRejectsPaidQueryWithZeroAmount(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := client.User.Create().
		SetEmail("checkpaid-zero-amount@example.com").
		SetPasswordHash("hash").
		SetUsername("checkpaid-zero-amount-user").
		Save(ctx)
	require.NoError(t, err)

	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(88).
		SetPayAmount(88).
		SetFeeRate(0).
		SetRechargeCode("CHECKPAID-ZERO-AMOUNT").
		SetOutTradeNo("sub2_checkpaid_zero_amount").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusPending).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	userRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:       user.ID,
			Email:    user.Email,
			Username: user.Username,
			Balance:  0,
		},
	}
	redeemRepo := createPaymentOrderLifecycleRedeemRepo(t, ctx, client, order.RechargeCode, order.Amount)
	redeemService := NewRedeemService(
		redeemRepo,
		userRepo,
		nil,
		nil,
		nil,
		client,
		nil,
		nil,
	)
	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		resp: &payment.QueryOrderResponse{
			TradeNo: "upstream-trade-zero",
			Status:  payment.ProviderStatusPaid,
			Amount:  0,
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	got, err := svc.VerifyOrderByOutTradeNo(ctx, order.OutTradeNo, user.ID)
	require.NoError(t, err)
	require.Equal(t, order.OutTradeNo, provider.lastQueryTradeNo)
	require.Equal(t, OrderStatusPending, got.Status)
	require.Empty(t, got.PaymentTradeNo)

	reloaded, err := client.PaymentOrder.Get(ctx, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, reloaded.Status)
	require.Empty(t, reloaded.PaymentTradeNo)

	require.Equal(t, 0.0, userRepo.getByIDUser.Balance)
	require.Empty(t, redeemRepo.useCalls)
}

func TestVerifyOrderByOutTradeNoDoesNotCancelUnpaidUpstreamOrder(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := client.User.Create().
		SetEmail("checkpaid-pending@example.com").
		SetPasswordHash("hash").
		SetUsername("checkpaid-pending-user").
		Save(ctx)
	require.NoError(t, err)

	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(88).
		SetPayAmount(88).
		SetFeeRate(0).
		SetRechargeCode("CHECKPAID-PENDING").
		SetOutTradeNo("sub2_checkpaid_pending").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusPending).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		resp: &payment.QueryOrderResponse{
			TradeNo: order.OutTradeNo,
			Status:  payment.ProviderStatusPending,
			Amount:  0,
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		providersLoaded: true,
	}

	got, err := svc.VerifyOrderByOutTradeNo(ctx, order.OutTradeNo, user.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, got.Status)
	require.Equal(t, order.OutTradeNo, provider.lastQueryTradeNo)
	require.Zero(t, provider.cancelCalls)

	reloaded, err := client.PaymentOrder.Get(ctx, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, reloaded.Status)
}

func TestCancelOrderStillClosesUnpaidUpstreamOrder(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := client.User.Create().
		SetEmail("cancel-pending@example.com").
		SetPasswordHash("hash").
		SetUsername("cancel-pending-user").
		Save(ctx)
	require.NoError(t, err)

	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(88).
		SetPayAmount(88).
		SetFeeRate(0).
		SetRechargeCode("CANCEL-PENDING").
		SetOutTradeNo("sub2_cancel_pending").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusPending).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		resp: &payment.QueryOrderResponse{
			TradeNo: order.OutTradeNo,
			Status:  payment.ProviderStatusPending,
			Amount:  0,
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		providersLoaded: true,
	}

	outcome, err := svc.CancelOrder(ctx, order.ID, user.ID)
	require.NoError(t, err)
	require.Equal(t, checkPaidResultCancelled, outcome)
	require.Equal(t, order.OutTradeNo, provider.lastCancelTradeNo)
	require.Equal(t, 1, provider.cancelCalls)

	reloaded, err := client.PaymentOrder.Get(ctx, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCancelled, reloaded.Status)
}

func TestReconcilePendingPaymentOrdersBackfillsPaidOrder(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := client.User.Create().
		SetEmail("wxpay-reconcile@example.com").
		SetPasswordHash("hash").
		SetUsername("wxpay-reconcile-user").
		Save(ctx)
	require.NoError(t, err)

	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(50).
		SetPayAmount(50).
		SetFeeRate(0).
		SetRechargeCode("WXPAY-RECONCILE").
		SetOutTradeNo("sub2_wxpay_reconcile").
		SetPaymentType(payment.TypeWxpay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusPending).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	userRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:       user.ID,
			Email:    user.Email,
			Username: user.Username,
			Balance:  0,
		},
	}
	userRepo.updateBalanceFn = func(ctx context.Context, id int64, amount float64) error {
		require.Equal(t, user.ID, id)
		if userRepo.getByIDUser != nil {
			userRepo.getByIDUser.Balance += amount
		}
		return nil
	}
	redeemRepo := createPaymentOrderLifecycleRedeemRepo(t, ctx, client, order.RechargeCode, order.Amount)
	redeemService := NewRedeemService(
		redeemRepo,
		userRepo,
		nil,
		nil,
		nil,
		client,
		nil,
		nil,
	)
	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		key: payment.TypeWxpay,
		resp: &payment.QueryOrderResponse{
			TradeNo: "wxpay-upstream-trade-123",
			Status:  payment.ProviderStatusPaid,
			Amount:  50,
			Metadata: map[string]string{
				"trade_state": "SUCCESS",
			},
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	recovered, err := svc.ReconcilePendingPaymentOrders(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, recovered)
	require.Equal(t, order.OutTradeNo, provider.lastQueryTradeNo)
	require.Zero(t, provider.cancelCalls)

	reloaded, err := client.PaymentOrder.Get(ctx, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)
	require.Equal(t, "wxpay-upstream-trade-123", reloaded.PaymentTradeNo)
	require.Equal(t, 50.0, userRepo.getByIDUser.Balance)
	requirePaymentOrderLifecycleRedeemUsed(t, ctx, client, order.RechargeCode, user.ID)
}

func TestReconcilePendingEasyPayOrdersBackfillsPaidOrder(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	var queryCalls atomic.Int32
	providerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api.php", r.URL.Path)
		require.NoError(t, r.ParseForm())
		require.Equal(t, "order", r.Form.Get("act"))
		require.Equal(t, "sub2_easypay_reconcile", r.Form.Get("out_trade_no"))
		queryCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":1,"money":"50.00","trade_no":"easypay-upstream-trade-123"}`))
	}))
	t.Cleanup(providerServer.Close)
	instance := createPaymentOrderLifecycleEasyPayInstance(t, ctx, client, providerServer.URL)

	user, err := client.User.Create().
		SetEmail("easypay-reconcile@example.com").
		SetPasswordHash("hash").
		SetUsername("easypay-reconcile-user").
		Save(ctx)
	require.NoError(t, err)
	order := createPaymentOrderLifecycleOrder(t, ctx, client, user, paymentOrderLifecycleOrderOptions{
		outTradeNo:       "sub2_easypay_reconcile",
		paymentType:      payment.TypeAlipay,
		providerKey:      payment.TypeEasyPay,
		providerInstance: strconv.FormatInt(instance.ID, 10),
		status:           OrderStatusPending,
		createdAt:        time.Now().Add(-time.Minute),
		expiresAt:        time.Now().Add(time.Hour),
		initialized:      true,
		amount:           50,
	})

	userRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:       user.ID,
			Email:    user.Email,
			Username: user.Username,
			Balance:  0,
		},
	}
	userRepo.updateBalanceFn = func(ctx context.Context, id int64, amount float64) error {
		require.Equal(t, user.ID, id)
		userRepo.getByIDUser.Balance += amount
		return nil
	}
	redeemRepo := createPaymentOrderLifecycleRedeemRepo(t, ctx, client, order.RechargeCode, order.Amount)
	redeemService := NewRedeemService(redeemRepo, userRepo, nil, nil, nil, client, nil, nil)
	svc := newPaymentOrderLifecycleEasyPayService(client, userRepo, redeemService)

	recovered, err := svc.ReconcilePendingEasyPayOrders(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, recovered)
	require.Equal(t, int32(1), queryCalls.Load())

	reloaded, err := client.PaymentOrder.Get(ctx, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)
	require.Equal(t, "easypay-upstream-trade-123", reloaded.PaymentTradeNo)
	require.Equal(t, 50.0, userRepo.getByIDUser.Balance)
	requirePaymentOrderLifecycleRedeemUsed(t, ctx, client, order.RechargeCode, user.ID)

	logs, err := svc.GetOrderAuditLogs(ctx, order.ID)
	require.NoError(t, err)
	var reconciliationDetail map[string]any
	for _, log := range logs {
		if log.Action != "PAYMENT_RECONCILED" {
			continue
		}
		require.Equal(t, "system", log.Operator)
		require.NoError(t, json.Unmarshal([]byte(log.Detail), &reconciliationDetail))
	}
	require.Equal(t, "pending_easypay_sweep", reconciliationDetail["source"])
	require.Equal(t, payment.TypeEasyPay, reconciliationDetail["provider"])
	require.Equal(t, order.OutTradeNo, reconciliationDetail["queryRef"])
	require.Equal(t, "easypay-upstream-trade-123", reconciliationDetail["paymentTradeNo"])

	recovered, err = svc.ReconcilePendingEasyPayOrders(ctx)
	require.NoError(t, err)
	require.Zero(t, recovered)
	require.Equal(t, int32(1), queryCalls.Load())
	require.Equal(t, 50.0, userRepo.getByIDUser.Balance)
}

func TestReconcilePendingEasyPayOrdersFiltersCandidatesAndKeepsUnpaidPending(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	var queryCalls atomic.Int32
	var queriedOutTradeNo atomic.Value
	queriedOutTradeNo.Store("")
	providerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		queryCalls.Add(1)
		queriedOutTradeNo.Store(r.Form.Get("out_trade_no"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":0,"money":"0"}`))
	}))
	t.Cleanup(providerServer.Close)
	instance := createPaymentOrderLifecycleEasyPayInstance(t, ctx, client, providerServer.URL)
	instanceID := strconv.FormatInt(instance.ID, 10)

	user, err := client.User.Create().
		SetEmail("easypay-filter@example.com").
		SetPasswordHash("hash").
		SetUsername("easypay-filter-user").
		Save(ctx)
	require.NoError(t, err)
	now := time.Now()
	eligible := createPaymentOrderLifecycleOrder(t, ctx, client, user, paymentOrderLifecycleOrderOptions{
		outTradeNo: "sub2_easypay_eligible", paymentType: payment.TypeAlipay, providerKey: payment.TypeEasyPay,
		providerInstance: instanceID, status: OrderStatusPending, createdAt: now.Add(-time.Minute),
		expiresAt: now.Add(time.Hour), initialized: true, amount: 20,
	})
	createPaymentOrderLifecycleOrder(t, ctx, client, user, paymentOrderLifecycleOrderOptions{
		outTradeNo: "sub2_easypay_too_new", paymentType: payment.TypeAlipay, providerKey: payment.TypeEasyPay,
		providerInstance: instanceID, status: OrderStatusPending, createdAt: now,
		expiresAt: now.Add(time.Hour), initialized: true, amount: 20,
	})
	createPaymentOrderLifecycleOrder(t, ctx, client, user, paymentOrderLifecycleOrderOptions{
		outTradeNo: "sub2_easypay_expired", paymentType: payment.TypeAlipay, providerKey: payment.TypeEasyPay,
		providerInstance: instanceID, status: OrderStatusPending, createdAt: now.Add(-time.Minute),
		expiresAt: now.Add(-time.Second), initialized: true, amount: 20,
	})
	createPaymentOrderLifecycleOrder(t, ctx, client, user, paymentOrderLifecycleOrderOptions{
		outTradeNo: "sub2_easypay_uninitialized", paymentType: payment.TypeAlipay, providerKey: payment.TypeEasyPay,
		providerInstance: instanceID, status: OrderStatusPending, createdAt: now.Add(-time.Minute),
		expiresAt: now.Add(time.Hour), amount: 20,
	})
	easyPayWxpay := createPaymentOrderLifecycleOrder(t, ctx, client, user, paymentOrderLifecycleOrderOptions{
		outTradeNo: "sub2_easypay_wxpay", paymentType: payment.TypeWxpay, providerKey: payment.TypeEasyPay,
		providerInstance: instanceID, status: OrderStatusPending, createdAt: now.Add(-time.Minute),
		expiresAt: now.Add(time.Hour), initialized: true, amount: 20,
	})
	createPaymentOrderLifecycleOrder(t, ctx, client, user, paymentOrderLifecycleOrderOptions{
		outTradeNo: "sub2_official_alipay", paymentType: payment.TypeAlipay, providerKey: payment.TypeAlipay,
		status: OrderStatusPending, createdAt: now.Add(-time.Minute), expiresAt: now.Add(time.Hour),
		initialized: true, amount: 20,
	})
	createPaymentOrderLifecycleOrder(t, ctx, client, user, paymentOrderLifecycleOrderOptions{
		outTradeNo: "sub2_easypay_completed", paymentType: payment.TypeAlipay, providerKey: payment.TypeEasyPay,
		providerInstance: instanceID, status: OrderStatusCompleted, createdAt: now.Add(-time.Minute),
		expiresAt: now.Add(time.Hour), initialized: true, amount: 20,
	})

	svc := newPaymentOrderLifecycleEasyPayService(client, nil, nil)
	recovered, err := svc.ReconcilePendingEasyPayOrders(ctx)
	require.NoError(t, err)
	require.Zero(t, recovered)
	require.Equal(t, int32(1), queryCalls.Load())
	require.Equal(t, eligible.OutTradeNo, queriedOutTradeNo.Load())

	reloaded, err := client.PaymentOrder.Get(ctx, eligible.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, reloaded.Status)

	recovered, err = svc.ReconcilePendingPaymentOrders(ctx)
	require.NoError(t, err)
	require.Zero(t, recovered)
	require.Equal(t, int32(2), queryCalls.Load())
	require.Equal(t, easyPayWxpay.OutTradeNo, queriedOutTradeNo.Load())
}

func TestReconcilePendingEasyPayOrdersRejectsUnconfirmedPayment(t *testing.T) {
	for _, body := range []string{
		`{"code":0,"msg":"订单不存在"}`,
		`{"code":-1,"status":1,"trade_status":"TRADE_SUCCESS","money":"50.00"}`,
		`{"code":1,"status":1,"trade_status":"WAITING","money":"50.00"}`,
		`{"code":1,"status":1,"trade_status":"","money":"50.00"}`,
		`{"code":1,"status":1,"money":"NaN"}`,
	} {
		t.Run(body, func(t *testing.T) {
			ctx := context.Background()
			client := newPaymentOrderLifecycleTestClient(t)
			var queryCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				queryCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(server.Close)
			instance := createPaymentOrderLifecycleEasyPayInstance(t, ctx, client, server.URL)
			user, err := client.User.Create().SetEmail("unconfirmed@example.invalid").
				SetPasswordHash("hash").SetUsername("unconfirmed").Save(ctx)
			require.NoError(t, err)
			order := createPaymentOrderLifecycleOrder(t, ctx, client, user, paymentOrderLifecycleOrderOptions{
				outTradeNo: "sub2_unconfirmed", paymentType: payment.TypeAlipay, providerKey: payment.TypeEasyPay,
				providerInstance: strconv.FormatInt(instance.ID, 10), status: OrderStatusPending,
				createdAt: time.Now().Add(-time.Minute), expiresAt: time.Now().Add(time.Hour), initialized: true, amount: 50,
			})
			userRepo := &mockUserRepo{getByIDUser: &User{ID: user.ID, Email: user.Email, Username: user.Username}}
			userRepo.updateBalanceFn = func(_ context.Context, _ int64, amount float64) error {
				userRepo.getByIDUser.Balance += amount
				return nil
			}
			redeemRepo := createPaymentOrderLifecycleRedeemRepo(t, ctx, client, order.RechargeCode, order.Amount)
			redeemService := NewRedeemService(redeemRepo, userRepo, nil, nil, nil, client, nil, nil)
			svc := newPaymentOrderLifecycleEasyPayService(client, userRepo, redeemService)
			recovered, err := svc.ReconcilePendingEasyPayOrders(ctx)
			require.NoError(t, err)
			require.Zero(t, recovered, "未经确认的查询不得计为补单成功")
			require.Equal(t, int32(1), queryCalls.Load())
			reloaded, err := client.PaymentOrder.Get(ctx, order.ID)
			require.NoError(t, err)
			require.Equal(t, OrderStatusPending, reloaded.Status)
			require.Zero(t, userRepo.getByIDUser.Balance, "未确认支付不得入账")
		})
	}
}

func TestReconcilePendingEasyPayOrdersLimitsBatch(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	var queryCalls atomic.Int32
	providerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		queryCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":0,"money":"0"}`))
	}))
	t.Cleanup(providerServer.Close)
	instance := createPaymentOrderLifecycleEasyPayInstance(t, ctx, client, providerServer.URL)
	instanceID := strconv.FormatInt(instance.ID, 10)

	user, err := client.User.Create().
		SetEmail("easypay-limit@example.com").
		SetPasswordHash("hash").
		SetUsername("easypay-limit-user").
		Save(ctx)
	require.NoError(t, err)
	for i := 0; i < pendingEasyPayReconcileLimit+1; i++ {
		createPaymentOrderLifecycleOrder(t, ctx, client, user, paymentOrderLifecycleOrderOptions{
			outTradeNo: "sub2_easypay_limit_" + strconv.Itoa(i), paymentType: payment.TypeAlipay,
			providerKey: payment.TypeEasyPay, providerInstance: instanceID, status: OrderStatusPending,
			createdAt: time.Now().Add(-time.Minute), expiresAt: time.Now().Add(time.Hour),
			initialized: true, amount: 20,
		})
	}

	svc := newPaymentOrderLifecycleEasyPayService(client, nil, nil)
	recovered, err := svc.ReconcilePendingEasyPayOrders(ctx)
	require.NoError(t, err)
	require.Zero(t, recovered)
	require.Equal(t, int32(pendingEasyPayReconcileLimit), queryCalls.Load())
}

func TestReconcilePendingPaymentOrdersQueriesAlipayOrder(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := client.User.Create().
		SetEmail("alipay-reconcile@example.com").
		SetPasswordHash("hash").
		SetUsername("alipay-reconcile-user").
		Save(ctx)
	require.NoError(t, err)

	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(50).
		SetPayAmount(50).
		SetFeeRate(0).
		SetRechargeCode("ALIPAY-RECONCILE").
		SetOutTradeNo("sub2_alipay_reconcile").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusPending).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		key: payment.TypeAlipay,
		resp: &payment.QueryOrderResponse{
			TradeNo: order.OutTradeNo,
			Status:  payment.ProviderStatusPending,
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		providersLoaded: true,
	}

	recovered, err := svc.ReconcilePendingPaymentOrders(ctx)
	require.NoError(t, err)
	require.Zero(t, recovered)
	require.Equal(t, 1, provider.queryCalls)
	require.Equal(t, order.OutTradeNo, provider.lastQueryTradeNo)
}

func TestReconcilePendingPaymentOrders_OneCentOffsetFulfillsAndMismatchDoesNotCountRecovered(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := client.User.Create().
		SetEmail("reconcile-tolerance@example.com").
		SetPasswordHash("hash").
		SetUsername("reconcile-tolerance-user").
		Save(ctx)
	require.NoError(t, err)

	// Order 1: expected 20.00, upstream paid 20.01 (exact 1-cent float boundary #9521) -> fulfills.
	orderOK, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(20).
		SetPayAmount(20.00).
		SetFeeRate(0).
		SetRechargeCode("WXPAY-2001").
		SetOutTradeNo("sub2_wxpay_2001").
		SetPaymentType(payment.TypeWxpay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusPending).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	// Order 2: expected 20.00, upstream paid 15.00 (true mismatch) -> must NOT count as recovered,
	// and CancelOrder must NOT cancel an order that upstream reports as paid.
	orderMismatch, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(20).
		SetPayAmount(20.00).
		SetFeeRate(0).
		SetRechargeCode("ALIPAY-MISMATCH").
		SetOutTradeNo("sub2_alipay_mismatch").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusPending).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	userRepo := &mockUserRepo{
		getByIDUser: &User{ID: user.ID, Email: user.Email, Username: user.Username, Balance: 0},
	}
	userRepo.updateBalanceFn = func(ctx context.Context, id int64, amount float64) error {
		userRepo.getByIDUser.Balance += amount
		return nil
	}
	redeemRepo := &paymentOrderLifecycleRedeemRepo{
		codesByCode: map[string]*RedeemCode{
			orderOK.RechargeCode:       {ID: 101, Code: orderOK.RechargeCode, Type: RedeemTypeBalance, Value: 20, Status: StatusUnused},
			orderMismatch.RechargeCode: {ID: 102, Code: orderMismatch.RechargeCode, Type: RedeemTypeBalance, Value: 20, Status: StatusUnused},
		},
	}
	redeemService := NewRedeemService(redeemRepo, userRepo, nil, nil, nil, client, nil, nil)

	registry := payment.NewRegistry()
	wxProvider := &paymentOrderLifecycleQueryProvider{
		key: payment.TypeWxpay,
		resp: &payment.QueryOrderResponse{
			TradeNo: "wx-trade-2001",
			Status:  payment.ProviderStatusPaid,
			Amount:  20.01,
		},
	}
	alipayProvider := &paymentOrderLifecycleQueryProvider{
		key: payment.TypeAlipay,
		resp: &payment.QueryOrderResponse{
			TradeNo: "ali-trade-mismatch",
			Status:  payment.ProviderStatusPaid,
			Amount:  15.00,
		},
	}
	registry.Register(wxProvider)
	registry.Register(alipayProvider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	recovered, err := svc.ReconcilePendingPaymentOrders(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, recovered, "only fulfilled order should count as recovered")

	reloadedOK, err := client.PaymentOrder.Get(ctx, orderOK.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloadedOK.Status)
	require.Equal(t, 20.0, userRepo.getByIDUser.Balance)

	reloadedMismatch, err := client.PaymentOrder.Get(ctx, orderMismatch.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, reloadedMismatch.Status)

	cancelOutcome, err := svc.CancelOrder(ctx, orderMismatch.ID, user.ID)
	require.NoError(t, err)
	require.Equal(t, checkPaidResultAlreadyPaid, cancelOutcome)
	reloadedAfterCancel, err := client.PaymentOrder.Get(ctx, orderMismatch.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, reloadedAfterCancel.Status)
}

func TestVerifyOrderByOutTradeNoUsesOutTradeNoWhenPaymentTradeNoAlreadyExistsForAlipay(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := client.User.Create().
		SetEmail("checkpaid-existing-trade@example.com").
		SetPasswordHash("hash").
		SetUsername("checkpaid-existing-trade-user").
		Save(ctx)
	require.NoError(t, err)

	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(88).
		SetPayAmount(88).
		SetFeeRate(0).
		SetRechargeCode("CHECKPAID-EXISTING-TRADE-NO").
		SetOutTradeNo("sub2_checkpaid_use_out_trade_no").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("upstream-trade-existing").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusPending).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	userRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:       user.ID,
			Email:    user.Email,
			Username: user.Username,
			Balance:  0,
		},
	}
	userRepo.updateBalanceFn = func(ctx context.Context, id int64, amount float64) error {
		require.Equal(t, user.ID, id)
		if userRepo.getByIDUser != nil {
			userRepo.getByIDUser.Balance += amount
		}
		return nil
	}
	redeemRepo := createPaymentOrderLifecycleRedeemRepo(t, ctx, client, order.RechargeCode, order.Amount)
	redeemService := NewRedeemService(
		redeemRepo,
		userRepo,
		nil,
		nil,
		nil,
		client,
		nil,
		nil,
	)
	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		resp: &payment.QueryOrderResponse{
			TradeNo: "upstream-trade-existing",
			Status:  payment.ProviderStatusPaid,
			Amount:  88,
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	got, err := svc.VerifyOrderByOutTradeNo(ctx, order.OutTradeNo, user.ID)
	require.NoError(t, err)
	require.Equal(t, order.OutTradeNo, provider.lastQueryTradeNo)
	require.Equal(t, "upstream-trade-existing", got.PaymentTradeNo)
}

func TestPaymentOrderAllowsRegistryFallbackOnlyForLegacyOrdersWithoutPinnedProviderState(t *testing.T) {
	t.Parallel()

	require.True(t, paymentOrderAllowsRegistryFallback(&dbent.PaymentOrder{
		PaymentType: payment.TypeAlipay,
	}))

	instanceID := "12"
	require.False(t, paymentOrderAllowsRegistryFallback(&dbent.PaymentOrder{
		PaymentType:        payment.TypeAlipay,
		ProviderInstanceID: &instanceID,
	}))

	require.False(t, paymentOrderAllowsRegistryFallback(&dbent.PaymentOrder{
		PaymentType: payment.TypeAlipay,
		ProviderSnapshot: map[string]any{
			"schema_version":       2,
			"provider_instance_id": "12",
		},
	}))
}

func TestPaymentOrderQueryReferenceUsesOutTradeNoForOfficialProviders(t *testing.T) {
	t.Parallel()

	order := &dbent.PaymentOrder{
		PaymentType:    payment.TypeWxpay,
		OutTradeNo:     "sub2_out_trade_no",
		PaymentTradeNo: "wx-transaction-id",
	}

	require.Equal(t, "sub2_out_trade_no", paymentOrderQueryReference(order, &paymentOrderLifecycleQueryProvider{}))
	require.Equal(t, "sub2_out_trade_no", paymentOrderQueryReference(order, paymentFulfillmentTestProvider{
		key: payment.TypeWxpay,
	}))
}

func createPaymentOrderLifecycleEasyPayInstance(t *testing.T, ctx context.Context, client *dbent.Client, apiBase string) *dbent.PaymentProviderInstance {
	t.Helper()

	configJSON, err := json.Marshal(map[string]string{
		"pid":       "test-pid",
		"pkey":      "test-pkey",
		"apiBase":   apiBase,
		"notifyUrl": "https://api.example.com/api/v1/payment/webhook/easypay",
		"returnUrl": "https://app.example.com/payment/result",
	})
	require.NoError(t, err)
	encryptedConfig, err := payment.Encrypt(string(configJSON), []byte(paymentOrderLifecycleEasyPayEncryptionKey))
	require.NoError(t, err)

	instance, err := client.PaymentProviderInstance.Create().
		SetProviderKey(payment.TypeEasyPay).
		SetName("EasyPay test instance").
		SetConfig(encryptedConfig).
		SetSupportedTypes("alipay,wxpay").
		SetPaymentMode("popup").
		SetEnabled(true).
		Save(ctx)
	require.NoError(t, err)
	return instance
}

func newPaymentOrderLifecycleEasyPayService(client *dbent.Client, userRepo UserRepository, redeemService *RedeemService) *PaymentService {
	return &PaymentService{
		entClient:       client,
		registry:        payment.NewRegistry(),
		loadBalancer:    payment.NewDefaultLoadBalancer(client, []byte(paymentOrderLifecycleEasyPayEncryptionKey)),
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}
}

func createPaymentOrderLifecycleOrder(t *testing.T, ctx context.Context, client *dbent.Client, user *dbent.User, opts paymentOrderLifecycleOrderOptions) *dbent.PaymentOrder {
	t.Helper()

	amount := opts.amount
	if amount <= 0 {
		amount = 20
	}
	status := opts.status
	if status == "" {
		status = OrderStatusPending
	}
	createdAt := opts.createdAt
	if createdAt.IsZero() {
		createdAt = time.Now().Add(-time.Minute)
	}
	expiresAt := opts.expiresAt
	if expiresAt.IsZero() {
		expiresAt = time.Now().Add(time.Hour)
	}

	builder := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(amount).
		SetPayAmount(amount).
		SetFeeRate(0).
		SetRechargeCode("PAY-" + opts.outTradeNo).
		SetOutTradeNo(opts.outTradeNo).
		SetPaymentType(opts.paymentType).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(status).
		SetExpiresAt(expiresAt).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		SetCreatedAt(createdAt)
	if opts.providerKey != "" {
		builder.SetProviderKey(opts.providerKey)
	}
	if opts.providerInstance != "" {
		builder.SetProviderInstanceID(opts.providerInstance)
		builder.SetProviderSnapshot(map[string]any{
			"schema_version":       2,
			"provider_instance_id": opts.providerInstance,
			"provider_key":         opts.providerKey,
			"merchant_id":          "test-pid",
			"currency":             payment.DefaultPaymentCurrency,
		})
	}
	if opts.initialized {
		builder.SetPayURL("https://pay.example.com/" + opts.outTradeNo)
	}

	order, err := builder.Save(ctx)
	require.NoError(t, err)
	return order
}

func newPaymentOrderLifecycleTestClient(t *testing.T) *dbent.Client {
	t.Helper()

	db, err := sql.Open("sqlite", "file:payment_order_lifecycle?mode=memory&cache=shared&_fk=1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	ensurePaymentOrderLifecycleRedeemCodeSchema(t, db)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func createPaymentOrderLifecycleRedeemRepo(t *testing.T, ctx context.Context, client *dbent.Client, code string, value float64) *paymentOrderLifecycleRedeemRepo {
	t.Helper()

	created, err := client.RedeemCode.Create().
		SetCode(code).
		SetType(RedeemTypeBalance).
		SetValue(value).
		SetStatus(StatusUnused).
		SetValidityDays(30).
		Save(ctx)
	require.NoError(t, err)
	_, err = client.ExecContext(ctx, `UPDATE redeem_codes SET max_uses = 1, used_count = 0 WHERE id = $1`, created.ID)
	require.NoError(t, err)

	return &paymentOrderLifecycleRedeemRepo{
		client: client,
		codesByCode: map[string]*RedeemCode{
			code: {
				ID:           created.ID,
				Code:         code,
				Type:         RedeemTypeBalance,
				Value:        value,
				Status:       StatusUnused,
				MaxUses:      1,
				ValidityDays: 30,
				CreatedAt:    created.CreatedAt,
			},
		},
	}
}

func requirePaymentOrderLifecycleRedeemUsed(t *testing.T, ctx context.Context, client *dbent.Client, code string, userID int64) {
	t.Helper()

	rows, err := client.QueryContext(ctx, `
SELECT rc.used_count, rc.status, rcu.user_id
FROM redeem_codes rc
JOIN redeem_code_usages rcu ON rcu.redeem_code_id = rc.id
WHERE rc.code = $1
`, code)
	require.NoError(t, err)
	defer rows.Close()

	require.True(t, rows.Next())
	var (
		usedCount int
		status    string
		usedBy    int64
	)
	require.NoError(t, rows.Scan(&usedCount, &status, &usedBy))
	require.Equal(t, 1, usedCount)
	require.Equal(t, StatusUsed, status)
	require.Equal(t, userID, usedBy)
	require.NoError(t, rows.Err())
}

func ensurePaymentOrderLifecycleRedeemCodeSchema(t *testing.T, db *sql.DB) {
	t.Helper()

	_, err := db.Exec(`ALTER TABLE redeem_codes ADD COLUMN max_uses INTEGER NOT NULL DEFAULT 1`)
	if err != nil && !strings.Contains(err.Error(), "duplicate column name") {
		require.NoError(t, err)
	}
	_, err = db.Exec(`ALTER TABLE redeem_codes ADD COLUMN used_count INTEGER NOT NULL DEFAULT 0`)
	if err != nil && !strings.Contains(err.Error(), "duplicate column name") {
		require.NoError(t, err)
	}
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS redeem_code_usages (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	redeem_code_id INTEGER NOT NULL REFERENCES redeem_codes(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	type TEXT NOT NULL,
	value REAL NOT NULL,
	group_id INTEGER REFERENCES groups(id) ON DELETE SET NULL,
	validity_days INTEGER NOT NULL DEFAULT 30,
	used_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(redeem_code_id, user_id)
)`)
	require.NoError(t, err)
}

// Reproduces a production incident: the upstream status query failed with
// "connection reset by peer" right at expiry, and the order was expired
// without knowing whether it had been paid.
func TestExpireTimedOutOrdersKeepsOrderPendingWhenUpstreamQueryFails(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := client.User.Create().
		SetEmail("expire-query-failed@example.com").
		SetPasswordHash("hash").
		SetUsername("expire-query-failed-user").
		Save(ctx)
	require.NoError(t, err)

	createOrder := func(outTradeNo string, expiresAt time.Time) *dbent.PaymentOrder {
		order, err := client.PaymentOrder.Create().
			SetUserID(user.ID).
			SetUserEmail(user.Email).
			SetUserName(user.Username).
			SetAmount(100).
			SetPayAmount(100).
			SetFeeRate(0).
			SetRechargeCode("RC-" + outTradeNo).
			SetOutTradeNo(outTradeNo).
			SetPaymentType(payment.TypeAlipay).
			SetPaymentTradeNo("").
			SetOrderType(payment.OrderTypeBalance).
			SetStatus(OrderStatusPending).
			SetExpiresAt(expiresAt).
			SetClientIP("127.0.0.1").
			SetSrcHost("api.example.com").
			Save(ctx)
		require.NoError(t, err)
		return order
	}
	justTimedOut := createOrder("sub2_expire_query_failed_recent", time.Now().Add(-time.Minute))
	longTimedOut := createOrder("sub2_expire_query_failed_old", time.Now().Add(-paymentExpiryQueryRetryWindow-time.Minute))

	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{queryErr: errors.New("read: connection reset by peer")}
	registry.Register(provider)
	svc := &PaymentService{entClient: client, registry: registry, providersLoaded: true}

	expired, err := svc.ExpireTimedOutOrders(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, expired)
	require.Zero(t, provider.cancelCalls, "an order whose upstream status is unknown must not be closed upstream")

	reloaded, err := client.PaymentOrder.Get(ctx, justTimedOut.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, reloaded.Status, "a failed upstream query must not expire the order")

	reloaded, err = client.PaymentOrder.Get(ctx, longTimedOut.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusExpired, reloaded.Status, "after the retry window the order expires anyway")
}
