package client

import "encoding/xml"

// FIXML AcctInq (account inquiry) request/response structs, modelled on the
// Finacle FIXML AcctInq.xsd v10.2 sample pair this wrapper was built from.
// Field names mirror the XML element names (not idiomatic Go casing) so the
// mapping to the schema stays obvious; FinacleClient.AcctInq is the only
// place that should ever construct or read these directly — handlers get a
// *FinacleAcctInqRs back.

// finacleAcctInqFIXMLRequest is the outbound FIXML envelope.
type finacleAcctInqFIXMLRequest struct {
	XMLName        xml.Name `xml:"FIXML"`
	XMLNS          string   `xml:"xmlns,attr"`
	XMLNSXsi       string   `xml:"xmlns:xsi,attr"`
	SchemaLocation string   `xml:"xsi:schemaLocation,attr"`
	Header         struct {
		RequestHeader finacleRequestHeader `xml:"RequestHeader"`
	} `xml:"Header"`
	Body struct {
		AcctInqRequest struct {
			AcctInqRq finacleAcctInqRq `xml:"AcctInqRq"`
		} `xml:"AcctInqRequest"`
	} `xml:"Body"`
}

type finacleRequestHeader struct {
	MessageKey struct {
		RequestUUID           string `xml:"RequestUUID"`
		ServiceRequestID       string `xml:"ServiceRequestId"`
		ServiceRequestVersion string `xml:"ServiceRequestVersion"`
		ChannelID              string `xml:"ChannelId"`
		LanguageID             string `xml:"LanguageId"`
	} `xml:"MessageKey"`
	RequestMessageInfo struct {
		BankID           string `xml:"BankId"`
		TimeZone         string `xml:"TimeZone"`
		EntityID         string `xml:"EntityId"`
		EntityType       string `xml:"EntityType"`
		ArmCorrelationID string `xml:"ArmCorrelationId"`
		MessageDateTime  string `xml:"MessageDateTime"`
	} `xml:"RequestMessageInfo"`
	Security struct {
		Token struct {
			PasswordToken struct {
				UserID   string `xml:"UserId"`
				Password string `xml:"Password"`
			} `xml:"PasswordToken"`
		} `xml:"Token"`
		FICertToken            string `xml:"FICertToken"`
		RealUserLoginSessionID string `xml:"RealUserLoginSessionId"`
		RealUser               string `xml:"RealUser"`
		RealUserPwd            string `xml:"RealUserPwd"`
		SSOTransferToken       string `xml:"SSOTransferToken"`
	} `xml:"Security"`
}

type finacleAcctInqRq struct {
	AcctID struct {
		AcctID string `xml:"AcctId"`
	} `xml:"AcctId"`
}

// finacleAcctInqFIXMLResponse is the inbound FIXML envelope.
type finacleAcctInqFIXMLResponse struct {
	XMLName xml.Name `xml:"FIXML"`
	Header  struct {
		ResponseHeader finacleResponseHeader `xml:"ResponseHeader"`
	} `xml:"Header"`
	Body struct {
		AcctInqResponse struct {
			AcctInqRs       FinacleAcctInqRs `xml:"AcctInqRs"`
			AcctInqCustData string           `xml:"AcctInq_CustomData"`
		} `xml:"AcctInqResponse"`
	} `xml:"Body"`
}

type finacleResponseHeader struct {
	RequestMessageKey struct {
		RequestUUID           string `xml:"RequestUUID"`
		ServiceRequestID       string `xml:"ServiceRequestId"`
		ServiceRequestVersion string `xml:"ServiceRequestVersion"`
		ChannelID              string `xml:"ChannelId"`
	} `xml:"RequestMessageKey"`
	ResponseMessageInfo struct {
		BankID          string `xml:"BankId"`
		TimeZone        string `xml:"TimeZone"`
		MessageDateTime string `xml:"MessageDateTime"`
	} `xml:"ResponseMessageInfo"`
	UBUSTransaction       finacleTransactionStatus `xml:"UBUSTransaction"`
	HostTransaction       finacleTransactionStatus `xml:"HostTransaction"`
	HostParentTransaction finacleTransactionStatus `xml:"HostParentTransaction"`
}

type finacleTransactionStatus struct {
	Id     string `xml:"Id"`
	Status string `xml:"Status"`
}

// FinacleAcctInqRs is the decoded AcctInqRs block — what FinacleClient.AcctInq
// returns on success.
type FinacleAcctInqRs struct {
	AcctID             FinacleAcctID    `xml:"AcctId"`
	CustID             FinacleCustID    `xml:"CustId"`
	AcctOpenDt         string           `xml:"AcctOpenDt"`        // e.g. "2020-08-14T00:00:00.000"
	BankAcctStatusCode string           `xml:"BankAcctStatusCode"` // e.g. "A" — raw Finacle code, not decoded here (see handler/response for the known-codes mapping, kept deliberately small)
	AcctBal            []FinacleAcctBal `xml:"AcctBal"`
}

// FinacleAcctID is AcctInqRs/AcctId.
type FinacleAcctID struct {
	AcctID   string `xml:"AcctId"`
	AcctType struct {
		SchmCode string `xml:"SchmCode"`
		SchmType string `xml:"SchmType"`
	} `xml:"AcctType"`
	AcctCurr string `xml:"AcctCurr"`
	BankInfo struct {
		BankID     string `xml:"BankId"`
		Name       string `xml:"Name"`
		BranchID   string `xml:"BranchId"`
		BranchName string `xml:"BranchName"`
		PostAddr   struct {
			Addr1      string `xml:"Addr1"`
			Addr2      string `xml:"Addr2"`
			Addr3      string `xml:"Addr3"`
			City       string `xml:"City"`
			StateProv  string `xml:"StateProv"`
			PostalCode string `xml:"PostalCode"`
			Country    string `xml:"Country"`
			AddrType   string `xml:"AddrType"`
		} `xml:"PostAddr"`
	} `xml:"BankInfo"`
}

// FinacleCustID is AcctInqRs/CustId.
type FinacleCustID struct {
	CustID     string `xml:"CustId"`
	PersonName struct {
		LastName    string `xml:"LastName"`
		FirstName   string `xml:"FirstName"`
		MiddleName  string `xml:"MiddleName"`
		Name        string `xml:"Name"`
		TitlePrefix string `xml:"TitlePrefix"`
	} `xml:"PersonName"`
}

// FinacleAcctBal is one AcctInqRs/AcctBal entry. BalType is one of LEDGER,
// AVAIL, EFFAVL, FLOAT, LIEN, DRWPWR, ACCBAL, SHADOW, FUTBAL (seen in the
// sample response; Finacle may return others this wrapper does not special-
// case — they still come through untouched).
type FinacleAcctBal struct {
	BalType string `xml:"BalType"`
	BalAmt  struct {
		AmountValue  string `xml:"amountValue"`
		CurrencyCode string `xml:"currencyCode"`
	} `xml:"BalAmt"`
}
