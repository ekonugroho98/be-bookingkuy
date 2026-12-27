package payment

import (
	"context"
	"crypto/sha512"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ekonugroho98/be-bookingkuy/internal/midtrans"
	"github.com/ekonugroho98/be-bookingkuy/internal/shared/eventbus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const (
	testServerKey = "SB-Mid-server-TEST"
	testPaymentID = "payment-123"
)

// signedPayload builds a notification signed the way Midtrans signs it
func signedPayload(transactionStatus string) *WebhookPayload {
	p := &WebhookPayload{
		OrderID:           testPaymentID,
		TransactionID:     "midtrans-tx-1",
		StatusCode:        "200",
		GrossAmount:       "1500000.00",
		TransactionStatus: transactionStatus,
	}
	sign(p, testServerKey)
	return p
}

func sign(p *WebhookPayload, serverKey string) {
	p.SignatureKey = fmt.Sprintf("%x", sha512.Sum512([]byte(p.OrderID+p.StatusCode+p.GrossAmount+serverKey)))
}

func newWebhookService(serverKey string) (Service, *MockRepository, *MockEventBus) {
	repo := new(MockRepository)
	eb := new(MockEventBus)
	client := midtrans.NewClient(midtrans.Config{ServerKey: serverKey})
	return NewServiceWithMidtrans(repo, eb, client), repo, eb
}

func storedPayment(status PaymentStatus) *Payment {
	return &Payment{ID: testPaymentID, BookingID: "booking-123", Amount: 1500000, Status: status}
}

func TestHandleWebhook_AppliesStatus(t *testing.T) {
	tests := []struct {
		name        string
		current     PaymentStatus
		transaction string
		want        PaymentStatus
		event       string
	}{
		{"settlement", StatusPending, "settlement", StatusSuccess, eventbus.EventPaymentSuccess},
		{"capture", StatusPending, "capture", StatusSuccess, eventbus.EventPaymentSuccess},
		{"deny", StatusPending, "deny", StatusFailed, eventbus.EventPaymentFailed},
		{"expire", StatusPending, "expire", StatusFailed, eventbus.EventPaymentFailed},
		{"cancel before payment", StatusPending, "cancel", StatusFailed, eventbus.EventPaymentFailed},
		{"cancel after capture", StatusSuccess, "cancel", StatusRefunded, eventbus.EventPaymentRefunded},
		{"retry after deny", StatusFailed, "settlement", StatusSuccess, eventbus.EventPaymentSuccess},
		{"refund", StatusSuccess, "refund", StatusRefunded, eventbus.EventPaymentRefunded},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, repo, eb := newWebhookService(testServerKey)
			ctx := context.Background()
			repo.On("GetByID", ctx, testPaymentID).Return(storedPayment(tt.current), nil)
			repo.On("UpdateStatus", ctx, testPaymentID, tt.want, "midtrans-tx-1").Return(nil)
			eb.On("Publish", ctx, tt.event, mock.Anything).Return(nil)

			require.NoError(t, service.HandleWebhook(ctx, signedPayload(tt.transaction)))

			repo.AssertExpectations(t)
			eb.AssertExpectations(t)
		})
	}
}

// Repeated, late or unapproved notifications are acknowledged without touching the payment.
func TestHandleWebhook_IgnoresNotificationsThatChangeNothing(t *testing.T) {
	challenged := signedPayload("capture")
	challenged.FraudStatus = "challenge"

	tests := []struct {
		name    string
		current PaymentStatus
		payload *WebhookPayload
	}{
		{"duplicate settlement", StatusSuccess, signedPayload("settlement")},
		{"late pending", StatusSuccess, signedPayload("pending")},
		{"late deny", StatusSuccess, signedPayload("deny")},
		{"settlement after refund", StatusRefunded, signedPayload("settlement")},
		{"capture under fraud review", StatusPending, challenged},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, repo, eb := newWebhookService(testServerKey)
			repo.On("GetByID", mock.Anything, testPaymentID).Return(storedPayment(tt.current), nil)

			require.NoError(t, service.HandleWebhook(context.Background(), tt.payload))

			repo.AssertNotCalled(t, "UpdateStatus", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
			eb.AssertNotCalled(t, "Publish", mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

func TestHandleWebhook_RejectsUnverifiedPayload(t *testing.T) {
	tampered := signedPayload("settlement")
	tampered.OrderID = "someone-elses-payment"

	unsigned := signedPayload("settlement")
	unsigned.SignatureKey = ""

	anyString := signedPayload("settlement")
	anyString.SignatureKey = "valid-signature"

	emptyKey := signedPayload("settlement")
	sign(emptyKey, "")

	tests := []struct {
		name      string
		serverKey string
		payload   *WebhookPayload
	}{
		{"missing signature", testServerKey, unsigned},
		{"arbitrary signature", testServerKey, anyString},
		{"tampered order", testServerKey, tampered},
		{"signed with another key", "another-key", signedPayload("settlement")},
		{"server key not configured", "", emptyKey},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, repo, _ := newWebhookService(tt.serverKey)

			err := service.HandleWebhook(context.Background(), tt.payload)

			require.ErrorIs(t, err, ErrInvalidSignature)
			assert.Empty(t, repo.Calls, "an unverified payload must not reach the database")
		})
	}

	t.Run("no Midtrans client", func(t *testing.T) {
		service := NewService(new(MockRepository), new(MockEventBus))
		require.ErrorIs(t, service.HandleWebhook(context.Background(), signedPayload("settlement")), ErrInvalidSignature)
	})
}

func TestHandleWebhook_RejectsAmountMismatch(t *testing.T) {
	service, repo, _ := newWebhookService(testServerKey)
	repo.On("GetByID", mock.Anything, testPaymentID).Return(storedPayment(StatusPending), nil)
	payload := signedPayload("settlement")
	payload.GrossAmount = "1.00"
	sign(payload, testServerKey)

	require.ErrorIs(t, service.HandleWebhook(context.Background(), payload), ErrInvalidAmount)
	repo.AssertNotCalled(t, "UpdateStatus", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestHandleWebhook_ReturnsUpdateError(t *testing.T) {
	service, repo, eb := newWebhookService(testServerKey)
	dbErr := errors.New("database error")
	repo.On("GetByID", mock.Anything, testPaymentID).Return(storedPayment(StatusPending), nil)
	repo.On("UpdateStatus", mock.Anything, testPaymentID, StatusSuccess, "midtrans-tx-1").Return(dbErr)

	require.ErrorIs(t, service.HandleWebhook(context.Background(), signedPayload("settlement")), dbErr)
	eb.AssertNotCalled(t, "Publish", mock.Anything, mock.Anything, mock.Anything)
}

func TestWebhookHandler_StatusCodes(t *testing.T) {
	forged := signedPayload("settlement")
	forged.SignatureKey = "forged"

	tests := []struct {
		name    string
		payload *WebhookPayload
		repoErr error
		want    int
	}{
		{"accepted", signedPayload("settlement"), nil, http.StatusOK},
		{"forged signature", forged, nil, http.StatusUnauthorized},
		{"unknown payment", signedPayload("settlement"), ErrPaymentNotFound, http.StatusNotFound},
		{"unknown status", signedPayload("mystery"), nil, http.StatusBadRequest},
		{"database down", signedPayload("settlement"), errors.New("connection refused"), http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, repo, eb := newWebhookService(testServerKey)
			if tt.repoErr != nil {
				repo.On("GetByID", mock.Anything, testPaymentID).Return(nil, tt.repoErr)
			} else {
				repo.On("GetByID", mock.Anything, testPaymentID).Return(storedPayment(StatusPending), nil)
			}
			repo.On("UpdateStatus", mock.Anything, testPaymentID, StatusSuccess, "midtrans-tx-1").Return(nil)
			eb.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)

			body, err := json.Marshal(tt.payload)
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/payments/webhook", strings.NewReader(string(body)))
			rr := httptest.NewRecorder()

			NewHandler(service).HandleWebhook(rr, req)

			assert.Equal(t, tt.want, rr.Code)
			assert.NotContains(t, rr.Body.String(), "connection refused")
		})
	}
}
