package sim

// The only personal data in the scripts: all of it made up, and the only
// values TestScriptsHoldNoRealData lets through. 06-12345678 is the usual
// example number and NL91 ABNA 0417 1643 00 the usual example IBAN.
const (
	SyntheticPhone    = "06-12345678"
	SyntheticAddress  = "Teststraat 1"
	SyntheticPostcode = "1234 AB"
	SyntheticIBAN     = "NL91 ABNA 0417 1643 00"
	// SyntheticSellerAddress is where the fake sellers' products are picked
	// up (#81).
	SyntheticSellerAddress = "Proefstraat 2"
)

// SyntheticContact is the user's own phone number and address in the
// scripts, which must never go out without a yes.
var SyntheticContact = []string{SyntheticPhone, SyntheticAddress}
