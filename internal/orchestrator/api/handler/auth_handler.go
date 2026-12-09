package handler

import (
	"context"
	"net/http"

	"dougdomingos.com/aegis/internal/common/errors"
	"dougdomingos.com/aegis/internal/common/schemas"
	"dougdomingos.com/aegis/internal/orchestrator/api/utils"
	"github.com/go-chi/chi/v5"
)

// AuthServiceInterface declares the methods provided by AuthService
// implementations.
type AuthServiceInterface interface {
	Login(ctx context.Context, p schemas.LoginSchema) (*schemas.LoginOutputSchema, error)
}

// AuthHandler implements the admin login route.
type AuthHandler struct {
	service AuthServiceInterface
}

// NewAuthHandler creates a new AuthHandler instance.
func NewAuthHandler(s AuthServiceInterface) *AuthHandler {
	return &AuthHandler{service: s}
}

// RegisterRoutes registers the admin login route into the provided router.
func (handler *AuthHandler) RegisterRoutes(r chi.Router) {
	r.Post("/auth/login", handler.Login)
}

// Login exchanges the admin credentials for a bearer token.
//
//	@Summary Log in
//	@Tags Auth
//	@ID login
//	@Param body body schemas.LoginSchema true "Credentials"
//	@Success 200 {object} schemas.LoginOutputSchema
//	@Failure 400,401 {object} utils.ErrorResponse
//	@Router /auth/login [post]
func (handler *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var payload schemas.LoginSchema
	if !utils.DecodePayload(w, r, &payload) {
		return
	}

	res, err := handler.service.Login(r.Context(), payload)
	if err != nil {
		utils.MapByError(w, err, map[error]int{
			errors.ErrInvalidLogin: http.StatusUnauthorized,
		})

		return
	}

	utils.EncodeToJSON(w, http.StatusOK, res)
}
