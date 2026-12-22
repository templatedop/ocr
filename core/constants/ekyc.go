package constants

// eKYC source channels — how a customer's identity was electronically verified.
//
// The two channels are not interchangeable downstream. EKYCSourceEAadhar is the
// Aadhaar OTP flow: it exchanges the UID for a UIDAI vault handle, stored as
// customer_identity.reference_key, which the Aadhaar-authenticated NFS journeys
// (name change, address change, bank detail, CID merge) later resolve back to a
// UID. EKYCSourceDigiLocker is the DigiLocker (Meri Pehchaan) e-Aadhaar pull:
// it returns the verified profile directly and issues no vault handle, so those
// journeys cannot run off it.
//
// Storing the channel explicitly is what keeps that difference recoverable — an
// absent reference_key on its own is ambiguous, since legacy rows may lack one
// for unrelated reasons.
const (
	EKYCSourceDigiLocker = "DIGILOCKER"
	EKYCSourceEAadhar    = "EAADHAR"
)

// IsValidEKYCSource reports whether s is a recognised eKYC source.
func IsValidEKYCSource(s string) bool {
	return s == EKYCSourceDigiLocker || s == EKYCSourceEAadhar
}

// PANCaptureEnabled controls whether a PAN sent with customer creation or an
// eKYC update is used at all. While true, a PAN sent on create must be in the
// format AAAAA9999A, is stored on customer_identity (hash, encrypted, masked)
// and is used for de-duplication; a new eKYC customer who sends Aadhaar must
// send PAN too. While false, the PAN is dropped before the workflow starts and
// is neither stored nor used for de-duplication. PAN is not yet verified
// against NSDL/ITD.
const PANCaptureEnabled = true
