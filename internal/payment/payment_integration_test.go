package payment

import (
	"context"
	"testing"
	"time"

	"github.com/ekonugroho98/be-bookingkuy/internal/shared/eventbus"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// TestPaymentFlow_Integration tests the payment flow integration
func TestPaymentFlow_Integration(t *testing.T) {
	// Setup: Create in-memory event bus
	eventBus := eventbus.New()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Note: EventBus doesn't need Start(), it's already initialized

	// ========================================
	// TEST 1: Create Payment
	// ========================================
	t.Run("CreatePayment", func(t *testing.T) {
		// Setup: Create new mock for this test
		mockRepo := new(MockRepository)
		service := NewService(mockRepo, eventBus)

		t.Log("Testing create payment...")

		bookingID := "test-booking-123"
		amount := 1500000

		createReq := &CreatePaymentRequest{
			BookingID: bookingID,
			Provider:  ProviderMidtrans,
			Method:    "GOPAY",
		}

		// Mock repository expectations
		mockRepo.On("GetByBookingID", ctx, bookingID).Return(nil, ErrPaymentNotFound)
		mockRepo.On("Create", ctx, mock.AnythingOfType("*payment.Payment")).Return(nil)

		// Execute: Create payment
		newPayment, err := service.CreatePayment(ctx, createReq, amount)
		require.NoError(t, err, "Failed to create payment")
		require.NotNil(t, newPayment)
		require.Equal(t, bookingID, newPayment.BookingID)
		require.Equal(t, StatusPending, newPayment.Status)
		// Note: PaymentURL won't be generated without actual Midtrans client

		t.Logf("✅ Payment created: ID=%s, Status=%s", newPayment.ID, newPayment.Status)

		// Verify mock was called
		mockRepo.AssertExpectations(t)
	})

	// ========================================
	// TEST 2: Get Payment
	// ========================================
	t.Run("GetPayment", func(t *testing.T) {
		// Setup: Create new mock for this test
		mockRepo := new(MockRepository)
		service := NewService(mockRepo, eventBus)

		t.Log("Testing get payment...")

		paymentID := "test-payment-123"
		bookingID := "test-booking-456"
		amount := 1500000

		// Mock repository expectations
		mockRepo.On("GetByID", ctx, paymentID).Return(&Payment{
			ID:        paymentID,
			BookingID: bookingID,
			Amount:    amount,
			Status:    StatusSuccess,
			CreatedAt: time.Now(),
		}, nil)

		// Execute: Get payment
		retrievedPayment, err := service.GetPayment(ctx, paymentID)
		require.NoError(t, err, "Failed to get payment")
		require.NotNil(t, retrievedPayment)
		require.Equal(t, paymentID, retrievedPayment.ID)
		require.Equal(t, StatusSuccess, retrievedPayment.Status)

		t.Logf("✅ Payment retrieved: ID=%s, Status=%s", retrievedPayment.ID, retrievedPayment.Status)

		// Verify mock was called
		mockRepo.AssertExpectations(t)
	})

	// ========================================
	// TEST 3: Error Handling
	// ========================================
	t.Run("ErrorHandling", func(t *testing.T) {
		t.Run("PaymentNotFound", func(t *testing.T) {
			// Setup: Create new mock for this test
			mockRepo := new(MockRepository)
			service := NewService(mockRepo, eventBus)

			t.Log("Testing get payment for non-existent payment...")

			paymentID := "non-existent-payment"

			// Mock: Payment not found
			mockRepo.On("GetByID", ctx, paymentID).Return(nil, ErrPaymentNotFound)

			// Execute: Get payment
			_, err := service.GetPayment(ctx, paymentID)
			require.Error(t, err, "Should return error for non-existent payment")

			t.Logf("✅ Non-existent payment correctly rejected: %v", err)

			// Verify mock was called
			mockRepo.AssertExpectations(t)
		})
	})
}
