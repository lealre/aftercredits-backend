package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/lealre/movies-backend/internal/auth"
	"github.com/lealre/movies-backend/internal/logx"
	"github.com/lealre/movies-backend/internal/models"
	"github.com/lealre/movies-backend/internal/services/users"
)

func (api *API) GetUsers(w http.ResponseWriter, r *http.Request) {
	logger := logx.FromContext(r.Context())
	user := auth.GetUserFromContext(r.Context())

	if user.Role != models.RoleAdmin {
		respondWithForbidden(w)
		return
	}

	allUsers, err := users.GetAllUsers(api.Db, r.Context())
	if err != nil {
		logger.ErrorContext(r.Context(), "failed to get all users", "err", err)
		respondWithError(w, http.StatusInternalServerError, "Database lookup failed")
		return
	}

	respondWithJSON(w, http.StatusOK, users.AllUsersResponse{Users: allUsers})
}

func (api *API) GetUserById(w http.ResponseWriter, r *http.Request) {
	logger := logx.FromContext(r.Context())
	currnetUser := auth.GetUserFromContext(r.Context())

	userId := r.PathValue("id")
	if userId == "" {
		respondWithError(w, http.StatusBadRequest, "User id is required")
		return
	}

	if currnetUser.Id != userId {
		respondWithForbidden(w)
		return
	}

	user, err := users.GetUserById(api.Db, r.Context(), userId)
	if err != nil {
		logger.ErrorContext(r.Context(), "failed to get user by id", "err", err, "user_id", userId)
		respondWithError(w, http.StatusInternalServerError, "Database lookup failed")
		return
	}

	respondWithJSON(w, http.StatusOK, user)
}

func (api *API) GetUserMe(w http.ResponseWriter, r *http.Request) {
	logger := logx.FromContext(r.Context())
	currentUser := auth.GetUserFromContext(r.Context())

	user, err := users.GetUserById(api.Db, r.Context(), currentUser.Id)
	if err != nil {
		logger.ErrorContext(r.Context(), "failed to get user by id", "err", err)
		respondWithError(w, http.StatusInternalServerError, "Database lookup failed")
		return
	}

	respondWithJSON(w, http.StatusOK, user)
}

func (api *API) UpdateUserInfo(w http.ResponseWriter, r *http.Request) {
	logger := logx.FromContext(r.Context())
	currnetUser := auth.GetUserFromContext(r.Context())

	userId := r.PathValue("id")
	if userId == "" {
		respondWithError(w, http.StatusBadRequest, "User id is required")
		return
	}

	if currnetUser.Id != userId {
		respondWithForbidden(w)
		return
	}

	var req users.UpdateUserRequest
	// Only the fields a person may change about themselves are accepted. A
	// body that names anything else (a role, an active flag) is refused
	// outright rather than answered with a success that quietly ignored it.
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		logger.WarnContext(r.Context(), "failed to decode the request body", "err", err)
		respondWithError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	// With an identity provider, the address is the provider's to confirm.
	// Letting it be typed here would let one account sit on an address it
	// never proved it owns, and block that address's owner from signing up.
	if api.OIDC != nil && req.Email != "" && !strings.EqualFold(strings.TrimSpace(req.Email), currnetUser.Email) {
		respondWithError(w, http.StatusForbidden, "Your email address is managed by the sign-in provider")
		return
	}

	user, err := users.UpdateUserInfo(api.Db, r.Context(), userId, req)
	if err != nil {
		// Check custom erros from fileds validations
		if statusCode, ok := users.ErrorMap[err]; ok {
			respondWithError(w, statusCode, formatErrorMessage(err))
			return
		}
		logger.ErrorContext(r.Context(), "failed to update user info", "err", err, "user_id", userId)
		respondWithError(w, http.StatusInternalServerError, "Database lookup failed")
		return
	}

	respondWithJSON(w, http.StatusOK, user)
}

func (api *API) CreateUser(w http.ResponseWriter, r *http.Request) {
	logger := logx.FromContext(r.Context())

	// Registration is admin-only (see PublicPaths). AuthMiddleware has already
	// established a valid token; here we require it to be an admin's.
	currentUser := auth.GetUserFromContext(r.Context())
	if currentUser.Role != models.RoleAdmin {
		respondWithForbidden(w)
		return
	}

	var req users.NewUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		logger.ErrorContext(r.Context(), "failed to decode the request body", "err", err)
		respondWithError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	if strings.TrimSpace(req.Username) == "" && strings.TrimSpace(req.Email) == "" {
		respondWithError(w, http.StatusBadRequest, "Username or Email fields are required.")
		return
	}
	if req.Password == "" {
		respondWithError(w, http.StatusBadRequest, "Password field is required.")
		return
	}

	user, err := users.AddUser(api.Db, r.Context(), req)
	if err != nil {
		// Check custom erros from fileds validations
		if statusCode, ok := users.ErrorMap[err]; ok {
			respondWithError(w, statusCode, formatErrorMessage(err))
			return
		}
		logger.ErrorContext(r.Context(), "failed to add user", "err", err)
		respondWithError(w, http.StatusInternalServerError, "Failed to add user")
		return
	}

	respondWithJSON(w, http.StatusCreated, user)
}

func (api *API) DeleteUserById(w http.ResponseWriter, r *http.Request) {
	logger := logx.FromContext(r.Context())
	user := auth.GetUserFromContext(r.Context())

	userId := r.PathValue("id")
	if userId == "" {
		respondWithError(w, http.StatusBadRequest, "User id is required")
		return
	}

	if user.Id != userId {
		respondWithForbidden(w)
		return
	}

	if err := users.DeleteUserById(api.Db, r.Context(), userId); err != nil {
		if errors.Is(err, users.ErrUserNotFound) {
			logger.WarnContext(r.Context(), "self-deletion failed: user not found", "err", err)
			respondWithError(w, http.StatusNotFound, fmt.Sprintf("User with id %s not found", userId))
			return
		}
		logger.ErrorContext(r.Context(), "failed to delete user by id", "err", err, "user_id", userId)
		respondWithError(w, http.StatusInternalServerError, "Unexpected error while deleting user")
		return
	}

	respondWithJSON(w, http.StatusOK, DefaultResponse{Message: fmt.Sprintf("User with id %s deleted successfully", userId)})
}

// ChangePassword lets a signed-in user change their own password. It verifies
// the current password, applies the password policy, and — via the store —
// bumps token_version, invalidating every other session.
func (api *API) ChangePassword(w http.ResponseWriter, r *http.Request) {
	logger := logx.FromContext(r.Context())
	currentUser := auth.GetUserFromContext(r.Context())

	var req users.ChangePasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		logger.ErrorContext(r.Context(), "failed to decode the request body", "err", err)
		respondWithError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if req.CurrentPassword == "" || req.NewPassword == "" {
		respondWithError(w, http.StatusBadRequest, "currentPassword and newPassword are required")
		return
	}

	if err := users.ChangePassword(api.Db, r.Context(), currentUser.Id, req.CurrentPassword, req.NewPassword); err != nil {
		if statusCode, ok := users.ErrorMap[err]; ok {
			respondWithError(w, statusCode, formatErrorMessage(err))
			return
		}
		logger.ErrorContext(r.Context(), "failed to change password", "err", err)
		respondWithError(w, http.StatusInternalServerError, "Unexpected error while changing password")
		return
	}

	respondWithJSON(w, http.StatusOK, DefaultResponse{Message: "Password changed. All other sessions have been signed out."})
}

// LogoutEverywhere invalidates every token the caller holds (this one included)
// by bumping token_version. The client should discard its token after calling.
func (api *API) LogoutEverywhere(w http.ResponseWriter, r *http.Request) {
	logger := logx.FromContext(r.Context())
	currentUser := auth.GetUserFromContext(r.Context())

	if err := users.LogoutEverywhere(api.Db, r.Context(), currentUser.Id); err != nil {
		logger.ErrorContext(r.Context(), "failed to logout everywhere", "err", err)
		respondWithError(w, http.StatusInternalServerError, "Unexpected error while signing out")
		return
	}

	respondWithJSON(w, http.StatusOK, DefaultResponse{Message: "All sessions signed out"})
}

// SetUserActive is the admin kill switch: deactivate (or reinstate) another
// account. Deactivating revokes access on that user's next request.
func (api *API) SetUserActive(w http.ResponseWriter, r *http.Request) {
	logger := logx.FromContext(r.Context())
	currentUser := auth.GetUserFromContext(r.Context())

	if currentUser.Role != models.RoleAdmin {
		respondWithForbidden(w)
		return
	}

	userId := r.PathValue("id")
	if userId == "" {
		respondWithError(w, http.StatusBadRequest, "User id is required")
		return
	}

	var req users.SetActiveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		logger.ErrorContext(r.Context(), "failed to decode the request body", "err", err)
		respondWithError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if req.IsActive == nil {
		respondWithError(w, http.StatusBadRequest, "isActive is required")
		return
	}

	if err := users.SetUserActive(api.Db, r.Context(), userId, *req.IsActive); err != nil {
		if statusCode, ok := users.ErrorMap[err]; ok {
			respondWithError(w, statusCode, formatErrorMessage(err))
			return
		}
		logger.ErrorContext(r.Context(), "failed to set user active", "err", err, "user_id", userId)
		respondWithError(w, http.StatusInternalServerError, "Unexpected error while updating user")
		return
	}

	respondWithJSON(w, http.StatusOK, DefaultResponse{Message: "User updated"})
}
