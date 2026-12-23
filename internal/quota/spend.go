package quota

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"
)

type claudeMoney struct {
	Amount   *int64 `json:"amount_minor"`
	Currency string `json:"currency"`
	Exponent *int   `json:"exponent"`
}

func (m claudeMoney) places() int {
	if m.Exponent == nil {
		return 2
	}
	return *m.Exponent
}

func (m claudeMoney) format(currency string) string {
	if m.Amount == nil || *m.Amount < 0 || (m.Currency != "" && m.Currency != currency) {
		return ""
	}
	if len(currency) != 3 || strings.Trim(currency, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return ""
	}
	places := m.places()
	if places < 0 || places > 6 {
		return ""
	}
	if places == 0 {
		return fmt.Sprintf("%s %d", currency, *m.Amount)
	}
	digits := fmt.Sprintf("%0*d", places+1, *m.Amount)
	point := len(digits) - places
	return currency + " " + digits[:point] + "." + digits[point:]
}

// Credit amounts are for the login owner only. They do not measure remaining
// plan usage or say whether a session may spend credits.
func claudeCreditNotes(fields map[string]json.RawMessage) ([]string, claudeMoney) {
	var spend struct {
		Used, Limit, Balance json.RawMessage
		Cap                  struct{ Money json.RawMessage }
	}
	var used, limit, balance claudeMoney
	if json.Unmarshal(fields["spend"], &spend) == nil {
		read := func(raw json.RawMessage) claudeMoney {
			var money claudeMoney
			if json.Unmarshal(raw, &money) != nil {
				return claudeMoney{}
			}
			return money
		}
		used, limit, balance = read(spend.Used), read(spend.Limit), read(spend.Balance)
		if limit.Amount == nil {
			limit = read(spend.Cap.Money)
		}
		if balance.Amount == nil {
			var major *json.Number
			if json.Unmarshal(spend.Balance, &major) == nil && major != nil {
				if value, err := major.Float64(); err == nil && value >= 0 && value < 1e12 {
					cents := int64(value*100 + 0.5)
					balance.Amount = &cents
				}
			}
		}
	}
	if used.Amount == nil && limit.Amount == nil && balance.Amount == nil {
		var extra struct {
			Used     *int64 `json:"used_credits"`
			Limit    *int64 `json:"monthly_limit"`
			Currency string `json:"currency"`
			Places   *int   `json:"decimal_places"`
		}
		if json.Unmarshal(fields["extra_usage"], &extra) != nil {
			return nil, claudeMoney{}
		}
		used = claudeMoney{extra.Used, extra.Currency, extra.Places}
		limit = claudeMoney{extra.Limit, extra.Currency, extra.Places}
	}
	currency := cmp.Or(used.Currency, limit.Currency, balance.Currency, "USD")
	var notes []string
	if spent := used.format(currency); spent != "" {
		line := "Usage credits spent: " + spent
		if cap := limit.format(currency); cap != "" {
			line += " of " + cap
		}
		notes = append(notes, line)
	}
	if left := balance.format(currency); left != "" {
		notes = append(notes, "Usage credits balance: "+left)
	}
	// Compare only amounts with the same reported units. A top-up
	// invalidates a refusal but does not enable spending credits.
	if balance.Amount == nil && used.format(currency) != "" && limit.format(currency) != "" && used.places() == limit.places() {
		left := max(*limit.Amount-*used.Amount, 0)
		balance = claudeMoney{Amount: &left, Currency: currency, Exponent: used.Exponent}
	}
	if balance.format(currency) == "" {
		return notes, claudeMoney{}
	}
	balance.Currency = currency
	return notes, balance
}

func (m claudeMoney) increasedFrom(old claudeMoney) bool {
	return old.Amount != nil && m.Amount != nil && m.Currency == old.Currency && m.places() == old.places() && *m.Amount > *old.Amount
}
