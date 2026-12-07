package buyer

// The agent's money and step limits (#78), in one place; the caps per account
// on messages, bids, open negotiations and money are the store's (#83,
// store.BuyerLimits). The daily budgets can be set with
// AI_BUYER_DAILY_BUDGET_USD and AI_BUYER_ACCOUNT_DAILY_USD.
const (
	// DefaultDailyBudgetUSD is the buyer agent's daily OpenAI budget, apart
	// from the scam check's.
	DefaultDailyBudgetUSD = 1.00
	// DefaultAccountDailyUSD is what the agent may spend on one account a
	// day (#83), within the daily budget; AI_BUYER_ACCOUNT_DAILY_USD sets it.
	DefaultAccountDailyUSD = 0.50
	// MaxNegotiationCostMicroUSD is the most the agent spends on one
	// negotiation ($0.25); reaching it stops the negotiation.
	MaxNegotiationCostMicroUSD = 250_000
	// MaxAISteps is the most steps the agent takes in one negotiation.
	MaxAISteps = 40
	// MaxAIErrorsInRow is how many failed model calls in a row make the agent
	// ask the user instead of trying again.
	MaxAIErrorsInRow = 3
)
