package booking

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ekonugroho98/be-bookingkuy/internal/hotelbeds"
	"github.com/ekonugroho98/be-bookingkuy/internal/pricing"
	"github.com/ekonugroho98/be-bookingkuy/internal/shared/eventbus"
	"github.com/ekonugroho98/be-bookingkuy/internal/testutil"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// TestBookingFlow_HotelbedsClient creates a booking through the real Hotelbeds HTTP client,
// with a local server standing in for the Hotelbeds API.
func TestBookingFlow_HotelbedsClient(t *testing.T) {
	var gotPath, gotSignature string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotSignature = r.Header.Get("X-Signature")
		fmt.Fprintf(w, `{"hotelCode":%q,"hotelName":"Test Hotel","rooms":[{"roomCode":%q,"roomName":"Deluxe Room",
			"available":true,"rates":[{"rateCode":"RATE-1","net":1500000,"gross":1500000,"currency":"IDR"}]}]}`,
			testutil.GetTestHotelID(), testutil.GetTestRoomID())
	}))
	defer server.Close()

	ctx := context.Background()
	mockRepo := new(MockRepository)
	mockRepo.On("Create", ctx, mock.AnythingOfType("*booking.Booking")).Return(nil)
	mockRepo.On("UpdateStatus", ctx, mock.AnythingOfType("string"), StatusAwaitingPayment).Return(nil)

	client := hotelbeds.NewClient("test-api-key", "test-secret", server.URL)
	service := NewService(mockRepo, eventbus.New(), pricing.NewService(), client)

	booking, err := service.CreateBooking(ctx, testutil.GetTestUserID(), &CreateBookingRequest{
		HotelID:     testutil.GetTestHotelID(),
		RoomID:      testutil.GetTestRoomID(),
		CheckIn:     time.Now().Add(24 * time.Hour),
		CheckOut:    time.Now().Add(48 * time.Hour),
		Guests:      2,
		PaymentType: PaymentTypePayNow,
	})

	require.NoError(t, err)
	require.Equal(t, StatusAwaitingPayment, booking.Status)
	require.Equal(t, 1500000, booking.TotalAmount)
	require.Equal(t, "IDR", booking.Currency)
	require.Equal(t, "/hotel-api/1.0/hotels/"+testutil.GetTestHotelID()+"/availability", gotPath)
	require.NotEmpty(t, gotSignature)
	mockRepo.AssertExpectations(t)
}

// TestBookingService_Integration validates service integration
func TestBookingService_Integration(t *testing.T) {
	// Setup: Create in-memory event bus
	eventBus := eventbus.New()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Note: EventBus doesn't need Start(), it's already initialized

	// Setup: Create pricing service
	pricingService := pricing.NewService()

	// Setup: Create mock HotelBeds client
	mockHotelbedsClient := new(MockHotelbedsClient)

	// Setup: Create mock repository
	mockRepo := new(MockRepository)

	// Setup: Create booking service
	service := NewService(mockRepo, eventBus, pricingService, mockHotelbedsClient)

	// Setup: Create test user
	userID := testutil.GetTestUserID()

	// ========================================
	// TEST 1: Create Booking with Mock
	// ========================================
	t.Run("CreateBooking", func(t *testing.T) {
		t.Log("Testing create booking with mock HotelBeds...")

		checkIn := time.Now().Add(24 * time.Hour)
		checkOut := time.Now().Add(48 * time.Hour)

		createReq := &CreateBookingRequest{
			HotelID:     testutil.GetTestHotelID(),
			RoomID:      testutil.GetTestRoomID(),
			CheckIn:     checkIn,
			CheckOut:    checkOut,
			Guests:      2,
			PaymentType: PaymentTypePayNow,
		}

		// Setup: Mock HotelBeds availability
		mockHotelbedsClient.On("GetHotelAvailability", ctx, mock.AnythingOfType("*hotelbeds.AvailabilityRequest")).Return(&hotelbeds.AvailabilityResponse{
			HotelCode:   testutil.GetTestHotelID(),
			HotelName:   "Test Hotel",
			IsAvailable: true,
			Rooms: []hotelbeds.Room{
				{
					RoomCode:  testutil.GetTestRoomID(),
					RoomName:  "Deluxe Room",
					Available: true,
					Price:     1500000,
					Currency:  "IDR",
				},
			},
			TotalPrice: 1500000,
			Currency:   "IDR",
		}, nil)

		mockHotelbedsClient.On("GetRoomRates", ctx, mock.AnythingOfType("*hotelbeds.RoomRateRequest")).Return(&hotelbeds.RoomRateResponse{
			HotelCode:  testutil.GetTestHotelID(),
			RoomCode:   testutil.GetTestRoomID(),
			RoomName:   "Deluxe Room",
			TotalPrice: 1500000,
			Currency:   "IDR",
			Rates: []hotelbeds.Rate{
				{
					RateCode: "RATE-1",
					Price:    1500000,
					Currency: "IDR",
				},
			},
		}, nil)

		// Setup: Mock repository
		mockRepo.On("Create", ctx, mock.AnythingOfType("*booking.Booking")).Return(nil)
		mockRepo.On("UpdateStatus", ctx, mock.AnythingOfType("string"), StatusAwaitingPayment).Return(nil)

		// Execute: Create booking
		newBooking, err := service.CreateBooking(ctx, userID, createReq)
		require.NoError(t, err, "Failed to create booking")
		require.NotNil(t, newBooking)
		require.Equal(t, userID, newBooking.UserID)
		require.Equal(t, testutil.GetTestHotelID(), newBooking.HotelID)
		require.Equal(t, testutil.GetTestRoomID(), newBooking.RoomID)
		require.Equal(t, StatusAwaitingPayment, newBooking.Status)
		require.NotEqual(t, 1000000, newBooking.TotalAmount, "Price should be real from HotelBeds API!")
		require.Equal(t, 1500000, newBooking.TotalAmount, "Price should match HotelBeds mock response")
		require.Equal(t, "IDR", newBooking.Currency)

		t.Logf("✅ Booking created: ID=%s, Reference=%s, Amount=%d %s",
			newBooking.ID, newBooking.BookingReference, newBooking.TotalAmount, newBooking.Currency)

		// Verify mocks were called
		mockHotelbedsClient.AssertExpectations(t)
		mockRepo.AssertExpectations(t)
	})

	// ========================================
	// TEST 2: Update Booking
	// ========================================
	t.Run("UpdateBooking", func(t *testing.T) {
		t.Log("Testing update booking...")

		bookingID := "test-booking-123"

		updateReq := &UpdateBookingRequest{
			GuestName:       "John Doe",
			GuestEmail:      "john@example.com",
			GuestPhone:      "+628123456789",
			SpecialRequests: "Late check-in requested",
		}

		// Setup: Mock get booking
		existingBooking := &Booking{
			ID:     bookingID,
			UserID: userID,
			Status: StatusAwaitingPayment,
		}

		mockRepo.On("GetByID", ctx, bookingID).Return(existingBooking, nil)
		mockRepo.On("Update", ctx, mock.AnythingOfType("*booking.Booking")).Return(nil)

		// Execute: Update booking
		updatedBooking, err := service.UpdateBooking(ctx, bookingID, updateReq)
		require.NoError(t, err, "Failed to update booking")
		require.NotNil(t, updatedBooking)
		require.Equal(t, "John Doe", updatedBooking.GuestName)
		require.Equal(t, "john@example.com", updatedBooking.GuestEmail)
		require.Equal(t, "+628123456789", updatedBooking.GuestPhone)
		require.Equal(t, "Late check-in requested", updatedBooking.SpecialRequests)

		t.Logf("✅ Booking updated: ID=%s", updatedBooking.ID)

		// Verify mocks were called
		mockRepo.AssertExpectations(t)
	})

	// ========================================
	// TEST 3: Cancel Booking
	// ========================================
	t.Run("CancelBooking", func(t *testing.T) {
		t.Log("Testing cancel booking...")

		bookingID := "test-booking-cancel"

		// Setup: Mock get booking (confirmed with supplier)
		existingBooking := &Booking{
			ID:                bookingID,
			UserID:            userID,
			Status:            StatusConfirmed,
			SupplierReference: "HB-SUPPLIER-123",
		}

		mockRepo.On("GetByID", ctx, bookingID).Return(existingBooking, nil)
		mockRepo.On("UpdateStatus", ctx, bookingID, StatusCancelled).Return(nil)

		// Setup: Mock HotelBeds cancellation
		mockHotelbedsClient.On("CancelBooking", ctx, "HB-SUPPLIER-123").Return(nil)

		// Execute: Cancel booking
		cancelledBooking, err := service.CancelBooking(ctx, bookingID)
		require.NoError(t, err, "Failed to cancel booking")
		require.NotNil(t, cancelledBooking)
		require.Equal(t, StatusCancelled, cancelledBooking.Status)

		t.Logf("✅ Booking cancelled: ID=%s, Status=%s", cancelledBooking.ID, cancelledBooking.Status)

		// Verify mocks were called
		mockHotelbedsClient.AssertExpectations(t)
		mockRepo.AssertExpectations(t)
	})
}
