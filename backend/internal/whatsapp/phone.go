package whatsapp

import "catetin-backend/internal/users"

// ErrInvalidPhone means a phone number could not be turned into E.164.
var ErrInvalidPhone = users.ErrInvalidPhone

// NormalizePhone returns raw as E.164; see users.NormalizePhone, which owns
// the rule now that the phone number is the account identity.
func NormalizePhone(raw string) (string, error) { return users.NormalizePhone(raw) }
