package main

import (
	"testing"

	"github.com/crewjam/saml"
)

func TestExtractSAMLIdentity(t *testing.T) {
	assertion := &saml.Assertion{
		Subject: &saml.Subject{NameID: &saml.NameID{Value: "alice@example.com"}},
		AttributeStatements: []saml.AttributeStatement{{
			Attributes: []saml.Attribute{
				{Name: "displayName", Values: []saml.AttributeValue{{Value: "Alice Wang"}}},
				{Name: "mail", Values: []saml.AttributeValue{{Value: "alice@example.com"}}},
				{Name: "groups", Values: []saml.AttributeValue{{Value: "ops"}, {Value: "dev"}}},
			},
		}},
	}
	login, displayName, email, groups := extractSAMLIdentity(assertion)
	if login != "alice@example.com" || displayName != "Alice Wang" || email != "alice@example.com" {
		t.Fatalf("SAML 身份解析错误: login=%q name=%q email=%q", login, displayName, email)
	}
	if len(groups) != 2 || groups[0] != "dev" || groups[1] != "ops" {
		t.Fatalf("SAML groups 解析错误: %v", groups)
	}
}

func TestExtractSAMLIdentityFallbacks(t *testing.T) {
	assertion := &saml.Assertion{
		Subject: &saml.Subject{NameID: &saml.NameID{Value: ""}},
		AttributeStatements: []saml.AttributeStatement{{
			Attributes: []saml.Attribute{
				{Name: "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name", Values: []saml.AttributeValue{{Value: "bob"}}},
				{Name: "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress", Values: []saml.AttributeValue{{Value: "bob@example.com"}}},
			},
		}},
	}
	login, displayName, email, _ := extractSAMLIdentity(assertion)
	if login == "" || displayName != "bob" || email != "bob@example.com" {
		t.Fatalf("SAML 回退解析错误: login=%q name=%q email=%q", login, displayName, email)
	}
}

func TestExtractSAMLIdentityRecognizesEduPersonAffiliationGroups(t *testing.T) {
	assertion := &saml.Assertion{
		Subject: &saml.Subject{NameID: &saml.NameID{Value: "carol"}},
		AttributeStatements: []saml.AttributeStatement{{
			Attributes: []saml.Attribute{{
				Name:         "urn:oid:1.3.6.1.4.1.5923.1.1.1.1",
				FriendlyName: "eduPersonAffiliation",
				Values:       []saml.AttributeValue{{Value: "kcloude:ops"}, {Value: "kcloude:dev"}},
			}},
		}},
	}
	_, _, _, groups := extractSAMLIdentity(assertion)
	if len(groups) != 2 || groups[0] != "kcloude:dev" || groups[1] != "kcloude:ops" {
		t.Fatalf("eduPersonAffiliation 组解析错误: %v", groups)
	}
}
