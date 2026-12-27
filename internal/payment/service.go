package payment

import (
	"context"
	"errors"
	"strconv"

	"github.com/ekonugroho98/be-bookingkuy/internal/midtrans"
	"github.com/ekonugroho98/be-bookingkuy/internal/shared/eventbus"
	"github.com/ekonugroho98/be-bookingkuy/internal/shared/logger"
)

// Service defines interface for payment business logic
type Service interface {
	CreatePayment(ctx context.Context, req *CreatePaymentRequest, amount int) (*Payment, error)
	HandleWebhook(ctx context.Context, payload *WebhookPayload) error
	GetPayment(ctx context.Context, paymentID string) (*Payment, error)
}

type service struct {
	repo           Repository
	eventBus       eventbus.EventBus
	midtransClient *midtrans.Client
	midtransMapper *midtrans.Mapper
}

// NewService creates a new payment service
func NewService(repo Repository, eb eventbus.EventBus) Service {
	return &service{
		repo:           repo,
		eventBus:       eb,
		midtransMapper: midtrans.NewMapper(),
	}
}

// NewServiceWithMidtrans creates a new payment service with Midtrans client
func NewServiceWithMidtrans(repo Repository, eb eventbus.EventBus, midtransClient *midtrans.Client) Service {
	return &service{
		repo:           repo,
		eventBus:       eb,
		midtransClient: midtransClient,
		midtransMapper: midtrans.NewMapper(),
	}
}

func (s *service) CreatePayment(ctx context.Context, req *CreatePaymentRequest, amount int) (*Payment, error) {
	// Check if payment already exists for this booking
	existingPayment, err := s.repo.GetByBookingID(ctx, req.BookingID)
	if err == nil && existingPayment != nil {
		// If payment exists and is still pending, return it
		if existingPayment.Status == StatusPending {
			logger.Infof("Pending payment already exists for booking %s", req.BookingID)
			return existingPayment, nil
		}
		// If payment is completed, return error
		return nil, errors.New("payment already completed for this booking")
	}

	// Create new payment
	payment := NewPayment(req.BookingID, req, amount)

	// Call payment provider based on provider type
	if req.Provider == ProviderMidtrans && s.midtransClient != nil {
		// Create Midtrans charge request
		chargeReq := s.midtransMapper.ToChargeRequestWithPaymentType(
			&midtrans.PaymentInput{
				OrderID:   payment.ID, // Use payment ID as order ID
				BookingID: payment.BookingID,
				Amount:    payment.Amount,
			},
			&midtrans.CustomerDetails{
				FirstName: "John",
				LastName:  "Doe",
				Email:     "customer@example.com",
				Phone:     "+628123456789",
			},
			midtrans.PaymentType(req.Method),
		)

		// Call Midtrans API
		chargeResp, err := s.midtransClient.Charge(chargeReq)
		if err != nil {
			logger.ErrorWithErr(err, "Failed to charge Midtrans")
			return nil, errors.New("failed to create payment with provider")
		}

		// Update payment with Midtrans response
		if chargeResp.TransactionID != "" {
			payment.ProviderRef = chargeResp.TransactionID
		}

		// Update payment URL
		if chargeResp.RedirectURL != "" {
			payment.PaymentURL = chargeResp.RedirectURL
		} else if chargeResp.PaymentURL != "" {
			payment.PaymentURL = chargeResp.PaymentURL
		}

		// Update payment method
		payment.Method = chargeResp.PaymentType
	} else {
		// Fallback to mock implementation
		payment.PaymentURL = s.generatePaymentURL(payment)
		logger.Warnf("Payment provider %s not implemented, using mock", req.Provider)
	}

	// Save payment
	if err := s.repo.Create(ctx, payment); err != nil {
		logger.ErrorWithErr(err, "Failed to create payment")
		return nil, errors.New("failed to create payment")
	}

	logger.Infof("Payment created: %s for booking %s", payment.ID, payment.BookingID)
	return payment, nil
}

// HandleWebhook applies a Midtrans notification to the matching payment.
// The signature is checked before anything else because the endpoint is public.
func (s *service) HandleWebhook(ctx context.Context, payload *WebhookPayload) error {
	if s.midtransClient == nil || !s.midtransClient.ValidateWebhookSignature(
		payload.OrderID,
		payload.StatusCode,
		payload.GrossAmount,
		payload.SignatureKey,
	) {
		return ErrInvalidSignature
	}

	// CreatePayment sends the payment ID to Midtrans as the order ID
	payment, err := s.repo.GetByID(ctx, payload.OrderID)
	if err != nil {
		return err
	}

	grossAmount, err := strconv.ParseFloat(payload.GrossAmount, 64)
	if err != nil || grossAmount != float64(payment.Amount) {
		return ErrInvalidAmount
	}

	newStatus, err := webhookStatus(payload, payment.Status)
	if err != nil {
		return err
	}

	// Midtrans repeats and reorders notifications, so ignore any that would not move the payment forward
	if !canTransition(payment.Status, newStatus) {
		logger.Infof("Ignoring Midtrans status %s for payment %s in status %s",
			payload.TransactionStatus, payment.ID, payment.Status)
		return nil
	}

	providerRef := payload.TransactionID
	if providerRef == "" {
		providerRef = payment.ProviderRef
	}
	if err := s.repo.UpdateStatus(ctx, payment.ID, newStatus, providerRef); err != nil {
		return err
	}

	if err := s.publishPaymentEvent(ctx, payment, newStatus); err != nil {
		logger.ErrorWithErr(err, "Failed to publish payment event")
	}

	logger.Infof("Payment %s updated to status: %s", payment.ID, newStatus)
	return nil
}

// webhookStatus converts a Midtrans notification to a payment status
func webhookStatus(payload *WebhookPayload, current PaymentStatus) (PaymentStatus, error) {
	// A card capture flagged by fraud detection is not paid until it is approved
	if payload.FraudStatus == "challenge" {
		return StatusPending, nil
	}

	switch midtrans.MapTransactionStatus(midtrans.TransactionStatus(payload.TransactionStatus)) {
	case "pending":
		return StatusPending, nil
	case "success":
		return StatusSuccess, nil
	case "failed":
		return StatusFailed, nil
	case "refunded":
		return StatusRefunded, nil
	case "cancelled":
		// Cancelling a captured payment returns the money
		if current == StatusSuccess {
			return StatusRefunded, nil
		}
		return StatusFailed, nil
	default:
		return "", ErrInvalidStatus
	}
}

func canTransition(from, to PaymentStatus) bool {
	switch from {
	case StatusPending:
		return to != StatusPending
	case StatusFailed:
		// The customer can retry a denied order with another payment method
		return to == StatusSuccess
	case StatusSuccess:
		return to == StatusRefunded
	default:
		return false
	}
}

func (s *service) GetPayment(ctx context.Context, paymentID string) (*Payment, error) {
	return s.repo.GetByID(ctx, paymentID)
}

func (s *service) generatePaymentURL(payment *Payment) string {
	// Mock implementation - in real scenario, this would call payment gateway API
	return "https://payment-gateway.example.com/pay/" + payment.ID
}

func (s *service) publishPaymentEvent(ctx context.Context, payment *Payment, status PaymentStatus) error {
	var eventType string
	switch status {
	case StatusSuccess:
		eventType = eventbus.EventPaymentSuccess
	case StatusFailed:
		eventType = eventbus.EventPaymentFailed
	case StatusRefunded:
		eventType = eventbus.EventPaymentRefunded
	default:
		return nil
	}

	return s.eventBus.Publish(ctx, eventType, map[string]interface{}{
		"payment_id": payment.ID,
		"booking_id": payment.BookingID,
		"amount":     payment.Amount,
		"currency":   payment.Currency,
		"status":     string(status),
		"provider":   string(payment.Provider),
	})
}
