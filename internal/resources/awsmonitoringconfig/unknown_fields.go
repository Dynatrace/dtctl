package awsmonitoringconfig

import (
	"github.com/Dynatrace/dtctl/internal/util/unknownfields"
)

// The monitoring-configuration document is read, modified and written back as
// a whole, so every struct in the value tree keeps the members it does not
// model (see package unknownfields). `-o yaml` prints the JSON shape, so
// MarshalJSON alone carries Extra to both output formats.

func (v *Value) UnmarshalJSON(data []byte) error {
	type plain Value
	extra, err := unknownfields.Unmarshal(data, (*plain)(v))
	if err != nil {
		return err
	}
	v.Extra = extra
	return nil
}

func (v Value) MarshalJSON() ([]byte, error) {
	type plain Value
	return unknownfields.Marshal(plain(v), v.Extra)
}

func (v *AWSConfig) UnmarshalJSON(data []byte) error {
	type plain AWSConfig
	extra, err := unknownfields.Unmarshal(data, (*plain)(v))
	if err != nil {
		return err
	}
	v.Extra = extra
	return nil
}

func (v AWSConfig) MarshalJSON() ([]byte, error) {
	type plain AWSConfig
	return unknownfields.Marshal(plain(v), v.Extra)
}

func (v *Credential) UnmarshalJSON(data []byte) error {
	type plain Credential
	extra, err := unknownfields.Unmarshal(data, (*plain)(v))
	if err != nil {
		return err
	}
	v.Extra = extra
	return nil
}

func (v Credential) MarshalJSON() ([]byte, error) {
	type plain Credential
	return unknownfields.Marshal(plain(v), v.Extra)
}

func (v *FlagConfig) UnmarshalJSON(data []byte) error {
	type plain FlagConfig
	extra, err := unknownfields.Unmarshal(data, (*plain)(v))
	if err != nil {
		return err
	}
	v.Extra = extra
	return nil
}

func (v FlagConfig) MarshalJSON() ([]byte, error) {
	type plain FlagConfig
	return unknownfields.Marshal(plain(v), v.Extra)
}

func (v *RegionalFlagConfig) UnmarshalJSON(data []byte) error {
	type plain RegionalFlagConfig
	extra, err := unknownfields.Unmarshal(data, (*plain)(v))
	if err != nil {
		return err
	}
	v.Extra = extra
	return nil
}

func (v RegionalFlagConfig) MarshalJSON() ([]byte, error) {
	type plain RegionalFlagConfig
	return unknownfields.Marshal(plain(v), v.Extra)
}

func (v *TagFilter) UnmarshalJSON(data []byte) error {
	type plain TagFilter
	extra, err := unknownfields.Unmarshal(data, (*plain)(v))
	if err != nil {
		return err
	}
	v.Extra = extra
	return nil
}

func (v TagFilter) MarshalJSON() ([]byte, error) {
	type plain TagFilter
	return unknownfields.Marshal(plain(v), v.Extra)
}

func (v *DtLabelMapping) UnmarshalJSON(data []byte) error {
	type plain DtLabelMapping
	extra, err := unknownfields.Unmarshal(data, (*plain)(v))
	if err != nil {
		return err
	}
	v.Extra = extra
	return nil
}

func (v DtLabelMapping) MarshalJSON() ([]byte, error) {
	type plain DtLabelMapping
	return unknownfields.Marshal(plain(v), v.Extra)
}

func (v *CustomNamespace) UnmarshalJSON(data []byte) error {
	type plain CustomNamespace
	extra, err := unknownfields.Unmarshal(data, (*plain)(v))
	if err != nil {
		return err
	}
	v.Extra = extra
	return nil
}

func (v CustomNamespace) MarshalJSON() ([]byte, error) {
	type plain CustomNamespace
	return unknownfields.Marshal(plain(v), v.Extra)
}

func (v *CustomMetric) UnmarshalJSON(data []byte) error {
	type plain CustomMetric
	extra, err := unknownfields.Unmarshal(data, (*plain)(v))
	if err != nil {
		return err
	}
	v.Extra = extra
	return nil
}

func (v CustomMetric) MarshalJSON() ([]byte, error) {
	type plain CustomMetric
	return unknownfields.Marshal(plain(v), v.Extra)
}
