package team

import (
	"errors"
	"slices"
	"strings"
)

var ErrInvalidPermissions = errors.New("invalid employee role or additional permissions")

var roleCapabilities = map[string][]string{
	"staff": {"files.write", "products.write", "orders.read", "orders.write", "customers.read", "customers.write", "discounts.read", "discounts.write", "content.write", "analytics.read"},
	// Translators read markets: the translation workbench starts from the market languages. They cannot change them.
	"marketer":  {"files.write", "discounts.read", "discounts.write", "content.write", "translations.write", "markets.read", "analytics.read"},
	"designer":  {"files.write", "content.write", "themes.write", "translations.write", "markets.read"},
	"developer": {"files.write", "content.write", "themes.write", "themes.code", "markets.read", "markets.write", "definitions.write"},
}

// basePermissions is what every employee has, whatever their role: the console's
// landing page, pickers and theme previews depend on it.
var basePermissions = []string{"products.read", "content.read", "files.read", "themes.read", "definitions.read", "resources.read", "shop.read", "team.access"}

// SelectablePermission is one permission a custom role may add to the base set
// (packages/contracts/team.md "Custom roles").
type SelectablePermission struct {
	Key string
	// Requires lists other selectable permissions that must be selected with it.
	Requires []string
	// includes lists permissions granted implicitly with this selection.
	includes []string
}

// Owner-only permissions (settings.manage, team.manage, billing.manage,
// integrations.manage) are deliberately absent: no employee input reaches them.
var catalogue = []SelectablePermission{
	{Key: "markets.read"}, {Key: "files.write"},
	{Key: "external_apps.use"}, {Key: "support.read"}, {Key: "support.reply", Requires: []string{"support.read"}},
	{Key: "forms.read"}, {Key: "forms.write", Requires: []string{"forms.read"}},
	{Key: "products.write"},
	{Key: "products.delete", Requires: []string{"products.write"}},
	{Key: "orders.read"},
	{Key: "orders.write", Requires: []string{"orders.read"}},
	{Key: "orders.refund", Requires: []string{"orders.write"}},
	{Key: "customers.read"},
	{Key: "customers.write", Requires: []string{"customers.read"}},
	{Key: "discounts.read"},
	{Key: "discounts.write", Requires: []string{"discounts.read"}},
	{Key: "content.write"},
	{Key: "themes.write"},
	{Key: "themes.code", Requires: []string{"themes.write"}},
	{Key: "markets.write", includes: []string{"markets.read"}},
	// Translators read markets: the workbench starts from the market languages.
	{Key: "translations.write", includes: []string{"markets.read"}},
	{Key: "definitions.write"},
	{Key: "analytics.read"},
}

// Catalogue lists the selectable permissions in display order.
func Catalogue() []SelectablePermission { return slices.Clone(catalogue) }

func selectable(key string) (SelectablePermission, bool) {
	for _, p := range catalogue {
		if p.Key == key {
			return p, true
		}
	}
	return SelectablePermission{}, false
}

// discountSelection expands the read access that existing discount writers already have.
func discountSelection(keys []string) []string {
	if slices.Contains(keys, "discounts.write") && !slices.Contains(keys, "discounts.read") {
		keys = append(slices.Clone(keys), "discounts.read")
		slices.Sort(keys)
	}
	return keys
}

// Selection validates a custom role's selected permissions and returns them
// sorted and unique, as stored. Unknown or owner-only keys and missing
// requirements are refused after expanding the implicit discount read access.
func Selection(selected []string) ([]string, error) {
	out := discountSelection(slices.Clone(selected))
	if out == nil {
		out = []string{}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	for _, key := range out {
		p, ok := selectable(key)
		if !ok {
			return nil, ErrInvalidPermissions
		}
		for _, required := range p.Requires {
			if !slices.Contains(out, required) {
				return nil, ErrInvalidPermissions
			}
		}
	}
	return out, nil
}

// CustomPermissions is what a member of a custom role with this selection may
// do: the base set, the selection and the reads it includes. It validates the
// selection again, so a stored key that left the catalogue fails closed.
func CustomPermissions(selected []string) ([]string, error) {
	selection, err := Selection(selected)
	if err != nil {
		return nil, err
	}
	out := append(slices.Clone(basePermissions), selection...)
	for _, key := range selection {
		p, _ := selectable(key)
		out = append(out, p.includes...)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// BuiltinRole is a fixed employee role expressed as a selection, so the Admin
// shows it in the same terms as a custom role and can start a new role from it.
type BuiltinRole struct {
	Key, Name   string
	Permissions []string
}

// BuiltinRoles derives each fixed role's selection from roleCapabilities.
func BuiltinRoles() []BuiltinRole {
	out := []BuiltinRole{{Key: "staff", Name: "Staff"}, {Key: "marketer", Name: "Marketer"}, {Key: "designer", Name: "Designer"}, {Key: "developer", Name: "Developer"}}
	for i := range out {
		out[i].Permissions = []string{}
		for _, p := range catalogue {
			if slices.Contains(roleCapabilities[out[i].Key], p.Key) {
				out[i].Permissions = append(out[i].Permissions, p.Key)
			}
		}
		slices.Sort(out[i].Permissions)
	}
	return out
}

// EmployeeRole excludes owner: team APIs cannot promote anyone into ownership.
func EmployeeRole(role string) bool { _, ok := roleCapabilities[role]; return ok }

func Permissions(role string, grants []string) ([]string, error) {
	if role == "owner" {
		return []string{"*"}, nil
	}
	defaults, ok := roleCapabilities[role]
	if !ok {
		return nil, ErrInvalidPermissions
	}
	out := append(slices.Clone(basePermissions), defaults...)
	for _, grant := range grants {
		if grant != "orders.refund" && grant != "products.delete" {
			return nil, ErrInvalidPermissions
		}
		dependency := "products.write"
		if grant == "orders.refund" {
			dependency = "orders.write"
		}
		if !slices.Contains(defaults, dependency) {
			return nil, ErrInvalidPermissions
		}
		if !slices.Contains(out, grant) {
			out = append(out, grant)
		}
	}
	slices.Sort(out)
	return out, nil
}

// Explicit classifications make newly introduced operations inaccessible to
// employees until reviewed. Bootstrap tests enumerate the registered API.
var operationPermissions = func() map[string]string {
	groups := map[string]string{
		"external_apps.use":   "launchExternalApp listAppEntries",
		"integrations.manage": "getKlaviyoSettings saveKlaviyoSettings disconnectKlaviyo listKlaviyoLists listKlaviyoDeliveries createIntegrationToken listIntegrationTokens getIntegrationToken revokeIntegrationToken deleteIntegrationToken listIntegrationRequests getIntegrationCatalog createIntegration listIntegrations getIntegration updateIntegration rotateIntegration revokeIntegration deleteIntegration commandWebhook getWebhook pauseWebhook resumeWebhook removeWebhook listWebhookDeliveries testWebhook retryWebhookDelivery runWebhookDelivery commandApplication pauseApplication removeApplication listApplications getApplication reconcileApplication listApplicationDeliveries testApplication retryApplicationDelivery runApplicationDelivery",
		"":                    "reviewDeveloperPublication publishDeveloperTheme getDeveloperPublication createDeveloperRevisionPreview prepareDeveloperUpload putDeveloperUploadBlob commitDeveloperUpload getDeveloperUpload abortDeveloperUpload getDeveloperRuntime inspectDeveloperAuthorization startDeveloperAuthorization exchangeDeveloperAuthorization refreshDeveloperAuthorization getDeveloperPageData getDeveloperMarkets queryDeveloperProducts listDeveloperPublicReviews searchDeveloperResources lookupDeveloperResources uploadDeveloperMedia listDeveloperCustomDataDefinitions getDeveloperCustomDataDefinition listDeveloperCustomDataFields listDeveloperCustomDataEntries getDeveloperCustomDataEntry listDeveloperThemes listDeveloperThemeHistory getDeveloperRevision getDeveloperRevisionFile restoreDeveloperRevision getDeveloperIdentity listDeveloperDevices revokeDeveloperDevice logoutDeveloperDevice getAccount updateAccount requestAccountRecovery resetAccountPassword requestAccountVerification verifyAccountEmail completeWooAuthorization signIn signOut signUp getHealth getInstance listStores createStore getStoreSetup acceptTeamInvitation listDeveloperFonts lookupDeveloperFonts developerFontFaces",
		"team.access":         "getTeamAccess",
		"team.manage":         "getTeam createTeamInvitation revokeTeamInvitation updateTeamMember suspendTeamMember reactivateTeamMember removeTeamMember listTeamRoles createTeamRole updateTeamRole deleteTeamRole",
		"shop.read":           "getShop getStoreGateways",
		"products.read":       "getDigitalOffers listInventoryLocations getInventoryStock listInventoryDocuments getInventoryDocument getInventoryReceipt getProductDiscoveryReport listProductDiscoveryRecommendations getProductRecommendations getProductDiscovery exportProductCSV readProductBatch listInventory searchProductTaxonomy listProductCollections listProducts queryProducts getProduct listVariations listTags listReviews getReviewMedia",
		"products.write":      "uploadDigitalFile prepareInventoryAllocation applyInventoryAllocation prepareInventoryCount applyInventoryCount prepareInventoryDocument applyInventoryDocument prepareInventoryTransition applyInventoryTransition saveProductRecommendations saveProductDiscovery setProductCollectionBatch setProductCollection previewProductCSV applyProductCSV batchEditProducts createProduct updateProduct setProductInventory setProductStockState updateVariations generateVariations moderateReview parseReviewImport importReviews",
		// Variation deletes inside updateVariations are checked by the handler
		// (products.VariationsChange.Permission).
		"products.delete":    "trashProduct",
		"orders.read":        "listOrderAttachments getOrderAttachmentFile downloadOrderArtwork listOrderDownloads getPurchaseWorkspace listShippingProviders listOrderShippingLabels quoteOrderShippingLabel getShippingLabelDocument listPaymentReceipts getPaymentReceipt getPaymentReceiptByOrder comparePaymentReceipt listUnmatchedWithdrawals getOrderEmailSender getOrderEmail getOrderPackingSlips listCheckoutRecoveries getCheckoutRecovery getOrderOperations getOrderAnnotations queryOrderWorkspace getOrderViews previewOrderShipments getManualOrderDraft listOrders getOrder listReviewInvitations",
		"orders.write":       "uploadOrderAttachment changeOrderAttachment manageOrderDownloads stopPurchaseContract quoteManualOrderShipping buyOrderShippingLabel voidOrderShippingLabel replenishPaymentStock approvePaymentDiscrepancy createPreviewTestOrder handleOrderPaymentAttention handleUnmatchedWithdrawal bulkAnnotateOrders issueCheckoutRecoveryLink revokeCheckoutRecoveryLink dismissCheckoutRecovery editOrderLines cancelOrder changeOrderLocations markOrderPaid recordCompanyDeposit sendOrderInvoice previewOrderInvoice resendOrderEmail authorizeOrderReturn resolveOrderRefundRestock receiveOrderReturn exchangeOrderReturn closeOrderReturn recheckOrderOperation reviewOrderOperation saveOrderViews annotateOrder resolveOrderServiceRequest createOrderShipments saveManualOrder updateOrderContact setOrderCustomerNote addOrderNote addOrderShipment deleteOrderShipment updateOrderShipment setOrderStatus sendReviewInvitation",
		"orders.refund":      "refundOrder claimPaymentRefund",
		"customers.read":     "listCompanyRecords listCustomers listRegisteredAccounts listGuestContributions getCustomer findReviewCustomer queryCustomerWorkspace getCustomerSegments getCustomerProfile exportCustomers",
		"customers.write":    "saveCompanyRecord validateCompanyVAT annotateCustomer saveCustomerProfile saveCustomerSegments bulkTagCustomers",
		"discounts.read":     "listDiscounts getDiscount listNativeDiscountRules getNativeDiscountRule listIssuedDiscountCodes listDiscountCodeBatches getDiscountCodeBatch simulateDiscountRules validateDiscountExpression",
		"discounts.write":    "createDiscount updateDiscount deleteDiscount previewDiscountPriorPriceImpact createNativeDiscountRule replaceNativeDiscountRule archiveNativeDiscountRule issueDiscountCode renameDiscountCode archiveDiscountCode createDiscountCodeBatch",
		"support.read":       "listSupportConversations readSupportConversation downloadSupportAttachment",
		"support.reply":      "manageSupportConversation",
		"forms.read":         "listForms getForm listFormSubmissions exportFormSubmissions",
		"forms.write":        "createForm updateForm deleteForm",
		"content.read":       "getBlogSettings listMenus getMenu customDataEntriesGet customDataEntriesList customDataObjectPreview",
		"content.write":      "saveBlogSettings createMenu deleteMenu updateMenu customDataEntriesCreate customDataEntriesUpdate customDataEntriesDelete",
		"files.read":         "listFiles getFile",
		"files.write":        "uploadFile importFile deleteFile updateFile uploadMedia",
		"themes.read":        "listThemeSchedules getThemeSchedule getThemeCode getThemeCodeFile reviewThemePublication getThemePublication decideDeveloperAuthorization listThemes getThemeCapabilities listThemeCatalog getThemeCatalogEntry getThemeCatalogCover getTheme getThemeSnapshot getThemeContent exportThemeTranslations listFonts lookupFonts",
		"themes.code":        "saveThemeCode getThemeCodeOperation cancelThemeCodeOperation importThemeZIP",
		"themes.write":       "scheduleThemePublication cancelThemeSchedule createTheme installThemeCatalogRelease reviewThemeDeletion deleteTheme renameTheme copyTheme getEditorContext saveThemeFiles createPreviewSession updatePreviewOverlay publishTheme updateTheme saveThemeContent transferThemeTranslations uploadFont",
		"markets.read":       "getCatalogs getCatalogCompanyLocations getCatalogPrices exportCatalogPriceList getMarkets getMarketReadiness",
		"markets.write":      "saveCatalogs saveCatalogCompanyLocations saveCatalogPrices resolveCatalogPriceList previewCatalogPriceList applyCatalogPriceList saveMarkets",
		"translations.write": "listTranslations getTranslation saveTranslation exportTranslations transferTranslations",
		"definitions.read":   "customDataTypes customDataFieldsList customDataFieldsGet customDataDefinitionsGet customDataDefinitionsList",
		"definitions.write":  "customDataFieldsCreate customDataFieldsUpdate customDataFieldsDelete customDataFieldsReindex customDataDefinitionsCreate customDataDefinitionsUpdate customDataDefinitionsDelete",
		"resources.read":     "searchResources lookupResources",
		"analytics.read":     "getCommerceReport getBasicSalesReport getConsentReport",
		"settings.manage":    "getPurchaseReadiness configurePurchases publishPurchasePlan setPrimaryDomain listPaymentReconciliationFindings requestPaymentReconciliation acknowledgePaymentReconciliation connectShippingProvider disconnectShippingProvider getReviewSettings saveReviewSettings acknowledgeReviewDelivery getImportSession openImportSession endImportSession connectImportSource startImportPreview startImportWrite advanceImportJob stopImportJob resumeImportJob getMediaSettings changeMediaSettings listMediaCleanupReviews resolveMediaCleanupReview prepareInventoryLocation applyInventoryLocation rankInventoryLocations getCommerceSettings saveCommerceSettings getCheckoutFieldSettings saveCheckoutFieldSettings getCheckoutContent saveCheckoutContent savePolicy getOrderEmailDeliverability getNotificationSettings saveNotificationSettings listNotificationTemplates getNotificationTemplateLanguages saveNotificationLanguage restoreNotificationLanguage saveNotificationTemplate previewNotificationTemplate sendTestNotification listNotificationDeliveries resolveNotificationDelivery getEmailFeedback saveEmailFeedbackWebhook removeEmailSuppression getStorefrontURLs changeStorefrontURLs getShipping changeShipping getStoreExit requestStoreExit exportStoreConfiguration getStoreExitArchive requestStoreExitArchive downloadStoreExitArchiveObject listPrivacyErasures requestPrivacyErasure getPrivacyErasure listActivity getStore updateStore updateStoreSetup rotateStoreConnection rotateStoreConnectionKeys checkStoreConnection updateInventorySettings getStorePassword saveStorePassword scanStoreCompatibility getStorePerformance customDataReferences listProductFeeds saveProductFeedIDs createProductFeed resetProductFeed deleteProductFeed getGoogleTagManager saveGoogleTagManager getMetaConversions saveMetaConversions removeMetaConversions listSiteVerificationTags addSiteVerificationTag removeSiteVerificationTag",
	}
	out := map[string]string{}
	for permission, operations := range groups {
		for _, operation := range strings.Fields(operations) {
			out[operation] = permission
		}
	}
	return out
}()

func Required(operation, kind, ownerType string) (string, bool) {
	switch operation {
	case "getSupportSettings", "updateSupportSettings", "getSupportDuty", "updateSupportDuty",
		"getSupportCapacity", "previewSupportCapacity", "changeSupportCapacity":
		return "integrations.manage", true
	case "getAppWorkspace", "getAppRelease", "changeAppRelease", "listAppExtensions", "getAppPlacements", "updateAppPlacements", "previewAppPlacements",
		"lookupExternalApp", "previewExternalAppAuthorization", "decideExternalAppAuthorization",
		"browseExternalAppDirectory", "getExternalAppDirectoryIcon",
		"listExternalApps", "getExternalApp", "reduceExternalAppScopes", "uninstallExternalApp":
		return "external_apps.authorize", true
	case "returnPaymentEnrollment": // rechecks the owner of the original store
		return "", true
	case "getSystemUpdates", "requestSystemUpdate":
		return "settings.manage", true
	case "listPaymentEnrollments", "startPaymentEnrollment", "finishPaymentEnrollment", "statusPaymentEnrollment", "revokePaymentEnrollment", "activatePaymentEnrollment", "disablePaymentEnrollment":
		return "settings.manage", true
	case "listContent", "getContent", "createContent", "updateContent", "deleteContent":
		family := "content"
		switch kind {
		case "brands", "tags", "collections":
			family = "products"
		case "articles", "pages", "blogs":
		default:
			return "", false
		}
		mode := "write"
		if operation == "listContent" || operation == "getContent" {
			mode = "read"
		}
		return family + "." + mode, true
	case "customDataMetafieldsGet", "customDataMetafieldsPatch", "customDataContextsGet", "customDataContextsPatch":
		family := ""
		switch ownerType {
		case "product", "variant", "collection", "transfer":
			family = "products"
		case "page", "article", "blog", "metaobject":
			family = "content"
		case "file":
			family = "files"
		case "customer", "company", "company_location":
			family = "customers"
		case "order", "draft_order":
			family = "orders"
		case "location", "market", "shop":
			return "settings.manage", true
		default:
			return "", false
		}
		mode := "read"
		if operation == "customDataMetafieldsPatch" || operation == "customDataContextsPatch" {
			mode = "write"
		}
		return family + "." + mode, true
	}
	permission, known := operationPermissions[operation]
	return permission, known
}
