package web

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
)

// The price check is a job: the web app adds it, a scraper runs the search
// and stores the result, and the page polls GET /api/price-check/{id} until
// it is done. The web app itself never calls marktplaats.nl.
func registerPriceCheckRoutes(rt *routes, st *store.Store) {
	rt.user("POST /api/price-check", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var input struct {
			Query string `json:"query"`
			// Bids: also read the bids of the bid listings, after the price.
			Bids bool `json:"bids"`
		}
		if !readBody(w, r, &input) {
			return
		}
		query := strings.Join(strings.Fields(input.Query), " ")
		if utf8.RuneCountInString(query) < 2 || utf8.RuneCountInString(query) > 150 || !marktplaats.HasPattern(query, `[\pL\pN]`) {
			apiError(w, r, 400, i18n.E("web.price_check_query"))
			return
		}
		shared, err := st.SharedStatus()
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		if shared.BlockedReason != "" {
			apiError(w, r, 409, i18n.E("web.price_check_stopped"))
			return
		}
		start := st.StartPriceCheck
		if input.Bids {
			start = st.StartPriceCheckWithBids
		}
		id, err := start(r.Context(), account.ID, query, time.Now())
		if errors.Is(err, store.ErrPriceCheckBusy) {
			apiError(w, r, 409, err)
			return
		}
		if errors.Is(err, store.ErrPriceCheckLimit) {
			w.Header().Set("Retry-After", "3600")
			apiError(w, r, 429, err)
			return
		}
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(202)
		writeJSON(w, store.PriceCheck{ID: id, Status: "pending"})
	})
	rt.user("GET /api/price-check/{id}", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		id := r.PathValue("id")
		if !UUIDPattern.MatchString(id) {
			apiError(w, r, 404, store.ErrPriceCheckNotFound)
			return
		}
		check, err := st.GetPriceCheck(r.Context(), account.ID, id, time.Now())
		if errors.Is(err, store.ErrPriceCheckNotFound) {
			apiError(w, r, 404, err)
			return
		}
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		now := time.Now()
		if check.FinishedAt != nil && now.Sub(*check.FinishedAt) > store.BidsGiveUp {
			check.Result = deals.EndBidWait(check.Result)
		}
		// Stored once, read in the language of the request.
		check.Result = deals.LocalizePriceCheck(check.Result, i18n.FromRequest(r))
		check.Error, check.Code = store.NoteText(i18n.FromRequest(r), check.Error), store.NoteCode(check.Error)
		writeJSON(w, check)
	})
}
