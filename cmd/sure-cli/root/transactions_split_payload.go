package root

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"strings"

	"github.com/we-promise/sure-cli/internal/models"
)

func readTransactionSplitInput(o transactionSplitOpts, stdin io.Reader) ([]byte, error) {
	switch {
	case o.Splits != "" && o.SplitsFile != "":
		return nil, errors.New("provide only one of --splits or --splits-file")
	case o.Splits != "":
		return []byte(o.Splits), nil
	case o.SplitsFile == "-":
		return io.ReadAll(stdin)
	case o.SplitsFile != "":
		if _, err := regularFile("splits-file", o.SplitsFile); err != nil {
			return nil, err
		}
		return os.ReadFile(o.SplitsFile)
	default:
		return nil, errors.New("--splits or --splits-file is required")
	}
}

var transactionSplitInputKeys = map[string]bool{
	"amount": true, "amount_decimal": true, "name": true,
	"category_id": true, "category": true,
	"merchant_id": true, "merchant": true,
	"tag_ids": true, "tags": true, "excluded": true,
}

// What Sure's transaction partial prints besides the input keys. A child
// copied from "split show" (it has an id) may carry these; they are ignored.
var transactionSplitShowKeys = map[string]bool{
	"id": true, "entry_id": true, "date": true, "amount_cents": true,
	"signed_amount_cents": true, "currency": true, "notes": true,
	"external_id": true, "source": true, "user_modified": true,
	"classification": true, "kind": true, "split_parent": true,
	"account": true, "transfer": true, "created_at": true, "updated_at": true,
	// Added by we-promise/sure#5048.
	"investment_activity_label": true, "provider_type": true,
	"security_id": true, "exchange_rate": true, "amount_currency": true,
}

// buildTransactionSplitPayload accepts a bare array of children, or the object that
// "split show" prints (with or without its envelope).
func buildTransactionSplitPayload(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("splits is not valid JSON: %w", err)
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return nil, errors.New("splits must contain a single JSON value with no trailing data")
	}

	if obj, ok := parsed.(map[string]any); ok {
		if data, ok := obj["data"].(map[string]any); ok {
			obj = data
		}
		parsed = obj["children"]
	}
	items, ok := parsed.([]any)
	if !ok || len(items) == 0 {
		return nil, errors.New("splits must be a non-empty JSON array")
	}

	splits := make([]map[string]any, 0, len(items))
	for i, item := range items {
		child, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("split %d must be an object", i+1)
		}
		split, err := buildTransactionSplitChild(child)
		if err != nil {
			return nil, fmt.Errorf("split %d: %w", i+1, err)
		}
		splits = append(splits, split)
	}

	return map[string]any{"split": map[string]any{"splits": splits}}, nil
}

func buildTransactionSplitChild(child map[string]any) (map[string]any, error) {
	_, fromShow := child["id"]
	for key := range child {
		if !transactionSplitInputKeys[key] && !(fromShow && transactionSplitShowKeys[key]) {
			return nil, fmt.Errorf("unknown field %q", key)
		}
	}

	if notes, ok := child["notes"].(string); ok && notes != "" {
		return nil, errors.New("has notes, which the split API does not keep on a child and would be lost; remove them from the input to proceed")
	}

	amount, err := transactionSplitChildAmount(child)
	if err != nil {
		return nil, err
	}
	split := map[string]any{"amount": amount}

	if v, ok := child["name"]; ok && v != nil {
		name, ok := v.(string)
		if !ok {
			return nil, errors.New("name must be a string")
		}
		if name != "" {
			split["name"] = name
		}
	}

	categoryID, err := transactionSplitChildCategoryID(child)
	if err != nil {
		return nil, err
	}
	if categoryID != "" {
		split["category_id"] = categoryID
	}

	merchantID, err := transactionSplitChildMerchantID(child)
	if err != nil {
		return nil, err
	}
	if merchantID != "" {
		split["merchant_id"] = merchantID
	}

	tagIDs, err := transactionSplitChildTagIDs(child)
	if err != nil {
		return nil, err
	}
	if len(tagIDs) > 0 {
		split["tag_ids"] = tagIDs
	}

	if v, ok := child["excluded"]; ok && v != nil {
		excluded, ok := v.(bool)
		if !ok {
			return nil, errors.New("excluded must be true or false")
		}
		split["excluded"] = excluded
	}

	return split, nil
}

// Amounts stay as the text the caller wrote: the server needs an exact sum,
// which a float round trip would break. show's "amount" is display-formatted ("$60.00"); amount_decimal is exact.
// When both are plain numbers and differ, either could be the edit, so refuse
// rather than guess.
func transactionSplitChildAmount(child map[string]any) (string, error) {
	exactValue, hasDecimal := child["amount_decimal"]
	shownValue, hasAmount := child["amount"]
	if !hasDecimal && !hasAmount {
		return "", errors.New("amount is required")
	}

	value := exactValue
	if !hasDecimal {
		value = shownValue
	} else if hasAmount {
		shown, exact := transactionSplitAmountText(shownValue), transactionSplitAmountText(exactValue)
		if models.IsDecimal(shown) && models.IsDecimal(exact) && !transactionSplitSameDecimal(shown, exact) {
			return "", fmt.Errorf("amount (%s) and amount_decimal (%s) disagree; edit amount_decimal, or remove it to use amount", shown, exact)
		}
	}

	amount := transactionSplitAmountText(value)
	if !models.IsDecimal(amount) {
		return "", fmt.Errorf("amount must be a plain decimal such as \"12.50\", got %v", value)
	}
	// Sure rounds each child to 4 decimals before checking the sum, so a
	// fifth would surface there as a sum error.
	if err := moneyColumn.check("amount", amount); err != nil {
		return "", err
	}
	return amount, nil
}

// An explicit category_id wins, null included: that clears the category.
// Otherwise a child copied from "split show" keeps its category.id.
func transactionSplitChildCategoryID(child map[string]any) (string, error) {
	id, _, err := transactionSplitChildRefID(child, "category")
	return id, err
}

// Sure gives a child without a merchant the parent's, so null cannot clear it.
func transactionSplitChildMerchantID(child map[string]any) (string, error) {
	id, explicitNull, err := transactionSplitChildRefID(child, "merchant")
	if explicitNull {
		return "", errors.New("merchant_id cannot be null: Sure gives a child without a merchant the parent's merchant; remove the field to accept that")
	}
	return id, err
}

// An explicit <name>_id wins over the <name>.id that "split show" prints.
func transactionSplitChildRefID(child map[string]any, name string) (id string, explicitNull bool, err error) {
	key := name + "_id"
	value, explicit := child[key]
	if explicit && value == nil {
		return "", true, nil
	}
	if !explicit {
		if child[name] == nil {
			return "", false, nil
		}
		nested, ok := child[name].(map[string]any)
		if !ok {
			return "", false, fmt.Errorf("%s must be an object with an id (use %s for a plain id)", name, key)
		}
		key = name + ".id"
		value = nested["id"]
	}
	id, ok := value.(string)
	if !ok {
		return "", false, fmt.Errorf("%s must be a string", key)
	}
	if strings.TrimSpace(id) == "" {
		return "", false, fmt.Errorf("%s must not be blank", key)
	}
	return id, false, nil
}

// An explicit tag_ids wins, empty or null included: that clears the tags.
// Otherwise a child copied from "split show" keeps its tags[].id.
func transactionSplitChildTagIDs(child map[string]any) ([]string, error) {
	if value, explicit := child["tag_ids"]; explicit {
		if value == nil {
			return nil, nil
		}
		items, ok := value.([]any)
		if !ok {
			return nil, errors.New("tag_ids must be an array of tag ids")
		}
		ids := make([]string, 0, len(items))
		for _, item := range items {
			id, ok := item.(string)
			if !ok {
				return nil, errors.New("tag_ids must be an array of tag ids")
			}
			ids = append(ids, id)
		}
		return ids, nil
	}

	value, ok := child["tags"]
	if !ok || value == nil {
		return nil, nil
	}
	errShape := errors.New("tags must be objects with an id, as \"split show\" prints them; use tag_ids for plain ids")
	tags, ok := value.([]any)
	if !ok {
		return nil, errShape
	}
	ids := make([]string, 0, len(tags))
	for _, tag := range tags {
		obj, _ := tag.(map[string]any)
		id, ok := obj["id"].(string)
		if !ok {
			return nil, errShape
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func transactionSplitAmountText(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return ""
}

func transactionSplitSameDecimal(a, b string) bool {
	x, okX := new(big.Rat).SetString(a)
	y, okY := new(big.Rat).SetString(b)
	return okX && okY && x.Cmp(y) == 0
}
