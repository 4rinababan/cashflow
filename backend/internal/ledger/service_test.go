package ledger

import (
	"context"
	"errors"
	"testing"
	"time"
)

func mustDate(t *testing.T, s string) time.Time {
	t.Helper()
	parsed, err := time.Parse(dateLayout, s)
	if err != nil {
		t.Fatalf("parse date %q: %v", s, err)
	}
	return parsed
}

// ----- Accounts -----

func TestService_CreateAccount_Succeeds(t *testing.T) {
	svc := newTestService()
	a, err := svc.CreateAccount(context.Background(), "user-1", "user-1", "Cash", "idr")
	if err != nil {
		t.Fatalf("CreateAccount() error = %v", err)
	}
	if a.Currency != "IDR" {
		t.Errorf("Currency = %q, want upper-cased IDR", a.Currency)
	}
}

func TestService_CreateAccount_RejectsAnEmptyName(t *testing.T) {
	svc := newTestService()
	if _, err := svc.CreateAccount(context.Background(), "user-1", "user-1", "  ", "IDR"); !errors.Is(err, ErrInvalidName) {
		t.Errorf("error = %v, want ErrInvalidName", err)
	}
}

func TestService_GetAccount_NeverReturnsAnotherUsersAccount(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, err := svc.CreateAccount(ctx, "user-a", "user-a", "Cash", "IDR")
	if err != nil {
		t.Fatalf("CreateAccount() error = %v", err)
	}

	if _, err := svc.GetAccount(ctx, "user-b", a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("user-b GetAccount(user-a's account) error = %v, want ErrNotFound", err)
	}
	if _, err := svc.GetAccount(ctx, "user-a", a.ID); err != nil {
		t.Errorf("user-a GetAccount(own account) error = %v, want nil", err)
	}
}

func TestService_UpdateAccount_RenamesAndArchives(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Cash", "IDR")

	newName := "Wallet"
	archived := true
	updated, err := svc.UpdateAccount(ctx, "user-1", a.ID, &newName, &archived)
	if err != nil {
		t.Fatalf("UpdateAccount() error = %v", err)
	}
	if updated.Name != "Wallet" || updated.ArchivedAt == nil {
		t.Errorf("updated = %+v, want renamed and archived", updated)
	}

	unarchived := false
	updated, err = svc.UpdateAccount(ctx, "user-1", a.ID, nil, &unarchived)
	if err != nil {
		t.Fatalf("UpdateAccount() unarchive error = %v", err)
	}
	if updated.ArchivedAt != nil {
		t.Errorf("ArchivedAt = %v, want nil after unarchiving", updated.ArchivedAt)
	}
}

func TestService_DeleteAccount_FailsWhileTransactionsReferenceIt(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Cash", "IDR")
	c, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Salary", DirectionIncome)

	if _, err := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
		AccountID: a.ID, CategoryID: c.ID, Direction: DirectionIncome,
		AmountMinor: 10000, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-01"),
	}); err != nil {
		t.Fatalf("CreateTransaction() error = %v", err)
	}

	if err := svc.DeleteAccount(ctx, "user-1", a.ID); !errors.Is(err, ErrInUse) {
		t.Errorf("DeleteAccount() error = %v, want ErrInUse", err)
	}
}

func TestService_CreateTransaction_SameIdempotencyKeyReturnsTheSameTransaction(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "ws-1", "user-1", "Cash", "IDR")
	c, _ := svc.CreateCategory(ctx, "ws-1", "user-1", "Food", DirectionExpense)
	in := CreateTransactionInput{
		AccountID: a.ID, CategoryID: c.ID, Direction: DirectionExpense,
		AmountMinor: 2500000, Currency: "IDR", OccurredAt: mustDate(t, "2026-11-17"),
		IdempotencyKey: "0f8fad5b-d9cb-469f-a165-70867728950e",
	}

	first, err := svc.CreateTransaction(ctx, "ws-1", "user-1", in)
	if err != nil {
		t.Fatalf("first CreateTransaction() error = %v", err)
	}
	replay, err := svc.CreateTransaction(ctx, "ws-1", "user-1", in)
	if err != nil {
		t.Fatalf("replayed CreateTransaction() error = %v", err)
	}
	if replay.ID != first.ID {
		t.Errorf("replay ID = %q, want the original %q (no duplicate)", replay.ID, first.ID)
	}
	if _, total, _ := svc.ListTransactions(ctx, "ws-1", TransactionFilter{}); total != 1 {
		t.Errorf("total = %d, want 1", total)
	}
}

func TestService_CreateTransaction_IdempotencyKeyIsScopedPerWorkspace(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	key := "shared-key-123"
	for _, ws := range []string{"ws-a", "ws-b"} {
		a, _ := svc.CreateAccount(ctx, ws, "user-1", "Cash", "IDR")
		c, _ := svc.CreateCategory(ctx, ws, "user-1", "Food", DirectionExpense)
		if _, err := svc.CreateTransaction(ctx, ws, "user-1", CreateTransactionInput{
			AccountID: a.ID, CategoryID: c.ID, Direction: DirectionExpense,
			AmountMinor: 1000, Currency: "IDR", OccurredAt: mustDate(t, "2026-11-17"),
			IdempotencyKey: key,
		}); err != nil {
			t.Fatalf("CreateTransaction(%s) error = %v", ws, err)
		}
		if _, total, _ := svc.ListTransactions(ctx, ws, TransactionFilter{}); total != 1 {
			t.Errorf("%s total = %d, want 1", ws, total)
		}
	}
}

func TestService_DeleteAccount_SucceedsWhenUnreferenced(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Cash", "IDR")

	if err := svc.DeleteAccount(ctx, "user-1", a.ID); err != nil {
		t.Fatalf("DeleteAccount() error = %v", err)
	}
	if _, err := svc.GetAccount(ctx, "user-1", a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetAccount() after delete error = %v, want ErrNotFound", err)
	}
}

// ----- Categories -----

func TestService_SeedDefaultCategories_CreatesTheStarterSet(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()

	if err := svc.SeedDefaultCategories(ctx, "user-1", "user-1"); err != nil {
		t.Fatalf("SeedDefaultCategories() error = %v", err)
	}

	cats, err := svc.ListCategories(ctx, "user-1")
	if err != nil {
		t.Fatalf("ListCategories() error = %v", err)
	}
	if len(cats) != 6 {
		t.Fatalf("len(cats) = %d, want 6", len(cats))
	}
}

func TestService_CreateCategory_RejectsAnInvalidKind(t *testing.T) {
	svc := newTestService()
	if _, err := svc.CreateCategory(context.Background(), "user-1", "user-1", "Food", Direction("sideways")); !errors.Is(err, ErrInvalidDirection) {
		t.Errorf("error = %v, want ErrInvalidDirection", err)
	}
}

func TestService_DeleteCategory_FailsWhileTransactionsReferenceIt(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Cash", "IDR")
	c, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Food", DirectionExpense)

	if _, err := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
		AccountID: a.ID, CategoryID: c.ID, Direction: DirectionExpense,
		AmountMinor: 5000, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-02"),
	}); err != nil {
		t.Fatalf("CreateTransaction() error = %v", err)
	}

	if err := svc.DeleteCategory(ctx, "user-1", c.ID); !errors.Is(err, ErrInUse) {
		t.Errorf("DeleteCategory() error = %v, want ErrInUse", err)
	}
}

// ----- Transactions -----

func TestService_CreateTransaction_RejectsADirectionCategoryKindMismatch(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Cash", "IDR")
	salary, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Salary", DirectionIncome)

	_, err := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
		AccountID: a.ID, CategoryID: salary.ID, Direction: DirectionExpense,
		AmountMinor: 1000, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-01"),
	})
	if !errors.Is(err, ErrCategoryKindMismatch) {
		t.Errorf("error = %v, want ErrCategoryKindMismatch", err)
	}
}

func TestService_CreateTransaction_RejectsANonPositiveAmount(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Cash", "IDR")
	c, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Food", DirectionExpense)

	_, err := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
		AccountID: a.ID, CategoryID: c.ID, Direction: DirectionExpense,
		AmountMinor: 0, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-01"),
	})
	if !errors.Is(err, ErrInvalidAmount) {
		t.Errorf("error = %v, want ErrInvalidAmount", err)
	}
}

func TestService_CreateTransaction_RejectsAnArchivedAccount(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Cash", "IDR")
	c, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Food", DirectionExpense)
	archived := true
	if _, err := svc.UpdateAccount(ctx, "user-1", a.ID, nil, &archived); err != nil {
		t.Fatalf("archive account: %v", err)
	}

	_, err := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
		AccountID: a.ID, CategoryID: c.ID, Direction: DirectionExpense,
		AmountMinor: 1000, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-01"),
	})
	if !errors.Is(err, ErrAccountArchived) {
		t.Errorf("error = %v, want ErrAccountArchived", err)
	}
}

func TestService_CreateTransaction_RejectsAnotherUsersAccountOrCategory(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "user-a", "user-a", "Cash", "IDR")
	c, _ := svc.CreateCategory(ctx, "user-a", "user-a", "Food", DirectionExpense)

	_, err := svc.CreateTransaction(ctx, "user-b", "user-b", CreateTransactionInput{
		AccountID: a.ID, CategoryID: c.ID, Direction: DirectionExpense,
		AmountMinor: 1000, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-01"),
	})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("error = %v, want ErrNotFound (user-b must not be able to post against user-a's account)", err)
	}
}

func TestService_AccountBalance_ReflectsIncomeAndExpenseAndIgnoresDeletedRows(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Cash", "IDR")
	salary, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Salary", DirectionIncome)
	food, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Food", DirectionExpense)

	income, err := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
		AccountID: a.ID, CategoryID: salary.ID, Direction: DirectionIncome,
		AmountMinor: 100000, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-01"),
	})
	if err != nil {
		t.Fatalf("CreateTransaction(income) error = %v", err)
	}
	if _, err := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
		AccountID: a.ID, CategoryID: food.ID, Direction: DirectionExpense,
		AmountMinor: 30000, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-02"),
	}); err != nil {
		t.Fatalf("CreateTransaction(expense) error = %v", err)
	}
	// A soft-deleted expense must not affect the balance.
	toDelete, err := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
		AccountID: a.ID, CategoryID: food.ID, Direction: DirectionExpense,
		AmountMinor: 999999, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-03"),
	})
	if err != nil {
		t.Fatalf("CreateTransaction(to-delete) error = %v", err)
	}
	if err := svc.DeleteTransaction(ctx, "user-1", toDelete.ID); err != nil {
		t.Fatalf("DeleteTransaction() error = %v", err)
	}

	got, err := svc.GetAccount(ctx, "user-1", a.ID)
	if err != nil {
		t.Fatalf("GetAccount() error = %v", err)
	}
	want := int64(100000 - 30000)
	if got.BalanceMinor != want {
		t.Errorf("BalanceMinor = %d, want %d (soft-deleted transaction must be excluded)", got.BalanceMinor, want)
	}
	_ = income
}

func TestService_UpdateTransaction_RevalidatesAgainstTheNewCategory(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Cash", "IDR")
	food, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Food", DirectionExpense)
	salary, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Salary", DirectionIncome)

	txn, err := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
		AccountID: a.ID, CategoryID: food.ID, Direction: DirectionExpense,
		AmountMinor: 1000, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-01"),
	})
	if err != nil {
		t.Fatalf("CreateTransaction() error = %v", err)
	}

	// Moving it to an income category without also changing direction must fail.
	newCategoryID := salary.ID
	if _, err := svc.UpdateTransaction(ctx, "user-1", txn.ID, UpdateTransactionInput{CategoryID: &newCategoryID}); !errors.Is(err, ErrCategoryKindMismatch) {
		t.Errorf("error = %v, want ErrCategoryKindMismatch", err)
	}

	// Changing both together is fine.
	newDirection := DirectionIncome
	updated, err := svc.UpdateTransaction(ctx, "user-1", txn.ID, UpdateTransactionInput{CategoryID: &newCategoryID, Direction: &newDirection})
	if err != nil {
		t.Fatalf("UpdateTransaction() error = %v", err)
	}
	if updated.CategoryID != salary.ID || updated.Direction != DirectionIncome {
		t.Errorf("updated = %+v, want moved to salary/income", updated)
	}
}

func TestService_ListTransactions_FiltersByAccountAndPaginates(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a1, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Cash", "IDR")
	a2, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Bank", "IDR")
	food, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Food", DirectionExpense)

	for i := 0; i < 3; i++ {
		if _, err := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
			AccountID: a1.ID, CategoryID: food.ID, Direction: DirectionExpense,
			AmountMinor: 1000, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-01"),
		}); err != nil {
			t.Fatalf("seed a1 transaction: %v", err)
		}
	}
	if _, err := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
		AccountID: a2.ID, CategoryID: food.ID, Direction: DirectionExpense,
		AmountMinor: 2000, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-01"),
	}); err != nil {
		t.Fatalf("seed a2 transaction: %v", err)
	}

	items, total, err := svc.ListTransactions(ctx, "user-1", TransactionFilter{AccountID: a1.ID})
	if err != nil {
		t.Fatalf("ListTransactions() error = %v", err)
	}
	if total != 3 || len(items) != 3 {
		t.Errorf("total = %d, len(items) = %d, want 3 and 3", total, len(items))
	}

	paged, total, err := svc.ListTransactions(ctx, "user-1", TransactionFilter{AccountID: a1.ID, Limit: 2, Offset: 1})
	if err != nil {
		t.Fatalf("ListTransactions() paged error = %v", err)
	}
	if total != 3 || len(paged) != 2 {
		t.Errorf("paged: total = %d, len(items) = %d, want 3 and 2", total, len(paged))
	}
}

func TestService_ListTransactions_FiltersByDirection(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	cash, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Cash", "IDR")
	food, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Food", DirectionExpense)
	salary, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Salary", DirectionIncome)
	seed := []struct {
		category  Category
		direction Direction
	}{{food, DirectionExpense}, {food, DirectionExpense}, {salary, DirectionIncome}}
	for _, s := range seed {
		if _, err := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
			AccountID: cash.ID, CategoryID: s.category.ID, Direction: s.direction,
			AmountMinor: 1000, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-01"),
		}); err != nil {
			t.Fatalf("seed transaction: %v", err)
		}
	}

	for _, tc := range []struct {
		direction Direction
		want      int
	}{{"", 3}, {DirectionExpense, 2}, {DirectionIncome, 1}} {
		items, total, err := svc.ListTransactions(ctx, "user-1", TransactionFilter{Direction: tc.direction})
		if err != nil {
			t.Fatalf("ListTransactions(%q) error = %v", tc.direction, err)
		}
		if total != tc.want || len(items) != tc.want {
			t.Errorf("direction %q: total = %d, len(items) = %d, want %d", tc.direction, total, len(items), tc.want)
		}
		for _, it := range items {
			if tc.direction != "" && it.Direction != tc.direction {
				t.Errorf("direction %q: got item with direction %q", tc.direction, it.Direction)
			}
		}
	}
}

func TestService_DeleteTransaction_IsASoftDelete(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "user-1", "user-1", "Cash", "IDR")
	c, _ := svc.CreateCategory(ctx, "user-1", "user-1", "Food", DirectionExpense)
	txn, _ := svc.CreateTransaction(ctx, "user-1", "user-1", CreateTransactionInput{
		AccountID: a.ID, CategoryID: c.ID, Direction: DirectionExpense,
		AmountMinor: 1000, Currency: "IDR", OccurredAt: mustDate(t, "2026-01-01"),
	})

	if err := svc.DeleteTransaction(ctx, "user-1", txn.ID); err != nil {
		t.Fatalf("DeleteTransaction() error = %v", err)
	}
	if _, err := svc.GetTransaction(ctx, "user-1", txn.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetTransaction() after delete error = %v, want ErrNotFound", err)
	}
	// The account itself is now free to hard-delete... no it is not: the
	// soft-deleted row still references it, and HasTransactions does not
	// distinguish soft-deleted rows (the FK still exists) — this is
	// deliberate: history is kept, so the account isn't either.
	if err := svc.DeleteAccount(ctx, "user-1", a.ID); !errors.Is(err, ErrInUse) {
		t.Errorf("DeleteAccount() after soft-deleting its only transaction: error = %v, want ErrInUse", err)
	}
}

// ----- Source and receipt photo -----

func photoFixture(t *testing.T) (*Service, *memoryDB, *fakePhotoAttacher, CreateTransactionInput) {
	t.Helper()
	svc, db, photos := newTestServiceWithPhotos()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "ws-1", "user-1", "Cash", "IDR")
	c, _ := svc.CreateCategory(ctx, "ws-1", "user-1", "Food", DirectionExpense)
	return svc, db, photos, CreateTransactionInput{
		AccountID: a.ID, CategoryID: c.ID, Direction: DirectionExpense,
		AmountMinor: 25000, Currency: "IDR", OccurredAt: mustDate(t, "2026-11-17"),
	}
}

func TestCreateTransaction_DefaultsSourceToApp(t *testing.T) {
	svc, _, _, in := photoFixture(t)
	tx, err := svc.CreateTransaction(context.Background(), "ws-1", "user-1", in)
	if err != nil {
		t.Fatalf("CreateTransaction() error = %v", err)
	}
	if tx.Source != SourceApp {
		t.Errorf("Source = %q, want %q", tx.Source, SourceApp)
	}
	in.Source = SourceWhatsApp
	tx, _ = svc.CreateTransaction(context.Background(), "ws-1", "user-1", in)
	if tx.Source != SourceWhatsApp {
		t.Errorf("Source = %q, want %q", tx.Source, SourceWhatsApp)
	}
	in.Source = "sms"
	if _, err := svc.CreateTransaction(context.Background(), "ws-1", "user-1", in); !errors.Is(err, ErrInvalidSource) {
		t.Errorf("error = %v, want ErrInvalidSource", err)
	}
}

func TestCreateTransaction_AttachesReceiptPhoto(t *testing.T) {
	svc, _, photos, in := photoFixture(t)
	in.ReceiptPhotoID = "photo-1"
	tx, err := svc.CreateTransaction(context.Background(), "ws-1", "user-1", in)
	if err != nil {
		t.Fatalf("CreateTransaction() error = %v", err)
	}
	if len(photos.attaches) != 1 || photos.attaches[0] != (attachCall{"ws-1", "photo-1", tx.ID}) {
		t.Errorf("attaches = %+v, want one call (ws-1, photo-1, %s)", photos.attaches, tx.ID)
	}
	if !tx.HasReceipt {
		t.Error("HasReceipt = false, want true")
	}
	got, _ := svc.GetTransaction(context.Background(), "ws-1", tx.ID)
	if !got.HasReceipt {
		t.Error("GetTransaction HasReceipt = false, want true")
	}
}

func TestCreateTransaction_UnattachablePhotoCreatesNothing(t *testing.T) {
	svc, _, photos, in := photoFixture(t)
	photos.checkErr = ErrInvalidReceiptPhoto
	in.ReceiptPhotoID = "photo-1"
	if _, err := svc.CreateTransaction(context.Background(), "ws-1", "user-1", in); !errors.Is(err, ErrInvalidReceiptPhoto) {
		t.Fatalf("error = %v, want ErrInvalidReceiptPhoto", err)
	}
	if _, total, _ := svc.ListTransactions(context.Background(), "ws-1", TransactionFilter{}); total != 0 {
		t.Errorf("total = %d, want 0 (no row created)", total)
	}
}

func TestCreateTransaction_PhotoWithoutAttacherIsInvalid(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	a, _ := svc.CreateAccount(ctx, "ws-1", "user-1", "Cash", "IDR")
	c, _ := svc.CreateCategory(ctx, "ws-1", "user-1", "Food", DirectionExpense)
	_, err := svc.CreateTransaction(ctx, "ws-1", "user-1", CreateTransactionInput{
		AccountID: a.ID, CategoryID: c.ID, Direction: DirectionExpense, AmountMinor: 1,
		Currency: "IDR", OccurredAt: mustDate(t, "2026-11-17"), ReceiptPhotoID: "photo-1",
	})
	if !errors.Is(err, ErrInvalidReceiptPhoto) {
		t.Errorf("error = %v, want ErrInvalidReceiptPhoto", err)
	}
}

func TestCreateTransaction_IdempotentReplayDoesNotReattach(t *testing.T) {
	svc, _, photos, in := photoFixture(t)
	in.ReceiptPhotoID = "photo-1"
	in.IdempotencyKey = "0f8fad5b-d9cb-469f-a165-70867728950e"
	first, err := svc.CreateTransaction(context.Background(), "ws-1", "user-1", in)
	if err != nil {
		t.Fatalf("first error = %v", err)
	}
	// A real photo store would now reject CheckAttachable (already attached);
	// the replay must not depend on it.
	photos.checkErr = errors.New("already attached")
	replay, err := svc.CreateTransaction(context.Background(), "ws-1", "user-1", in)
	if err != nil {
		t.Fatalf("replay error = %v", err)
	}
	if replay.ID != first.ID || !replay.HasReceipt {
		t.Errorf("replay = %+v, want same transaction with receipt", replay)
	}
	if len(photos.attaches) != 1 {
		t.Errorf("Attach called %d times, want 1", len(photos.attaches))
	}
}

func TestCreateTransaction_ReplayHealsAFailedAttach(t *testing.T) {
	svc, _, photos, in := photoFixture(t)
	in.ReceiptPhotoID = "photo-1"
	in.IdempotencyKey = "0f8fad5b-d9cb-469f-a165-70867728950e"
	photos.attachErr = errors.New("db down")
	if _, err := svc.CreateTransaction(context.Background(), "ws-1", "user-1", in); !errors.Is(err, photos.attachErr) {
		t.Fatalf("first error = %v, want the attach error", err)
	}
	photos.attachErr = nil
	healed, err := svc.CreateTransaction(context.Background(), "ws-1", "user-1", in)
	if err != nil {
		t.Fatalf("replay error = %v", err)
	}
	if !healed.HasReceipt || len(photos.attaches) != 2 {
		t.Errorf("HasReceipt = %v, attaches = %d, want true and 2", healed.HasReceipt, len(photos.attaches))
	}
	if _, total, _ := svc.ListTransactions(context.Background(), "ws-1", TransactionFilter{}); total != 1 {
		t.Errorf("total = %d, want 1", total)
	}
}

func TestDeleteTransaction_RemovesPhotoAndLeavesTombstone(t *testing.T) {
	svc, db, _, in := photoFixture(t)
	in.ReceiptPhotoID = "photo-1"
	tx, err := svc.CreateTransaction(context.Background(), "ws-1", "user-1", in)
	if err != nil {
		t.Fatalf("CreateTransaction() error = %v", err)
	}
	if err := svc.DeleteTransaction(context.Background(), "ws-1", tx.ID); err != nil {
		t.Fatalf("DeleteTransaction() error = %v", err)
	}
	if len(db.receipts) != 0 {
		t.Errorf("receipts = %v, want photo row removed", db.receipts)
	}
	if len(db.tombstones) != 1 || db.tombstones[0] != "photo-1" {
		t.Errorf("tombstones = %v, want [photo-1]", db.tombstones)
	}
}

func TestCreateTransaction_InfraErrorFromCheckIsNotInvalidReceiptPhoto(t *testing.T) {
	svc, _, photos, in := photoFixture(t)
	photos.checkErr = errors.New("dial tcp db.internal:5432: connection refused")
	in.ReceiptPhotoID = "photo-1"
	_, err := svc.CreateTransaction(context.Background(), "ws-1", "user-1", in)
	if err == nil || errors.Is(err, ErrInvalidReceiptPhoto) {
		t.Fatalf("error = %v, want a non-ErrInvalidReceiptPhoto error", err)
	}
	if _, total, _ := svc.ListTransactions(context.Background(), "ws-1", TransactionFilter{}); total != 0 {
		t.Errorf("total = %d, want 0", total)
	}
}
