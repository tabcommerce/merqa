package stores

import "tabcommerce.io/api/internal/persistence/postgres/sqlc"

// Each named collection always appears, including on a store with no settings.
func archiveConcepts(q *sqlc.Queries) []archiveConcept {
	return []archiveConcept{
		{"analytics.json", "Daily consent interactions and undelivered traffic counts.", []collection{
			{"consent_counts", pages(q.ExportConsentCounts)},
			{"undelivered_counts", pages(q.ExportSessionDrops)},
		}},
		{"preferences.json", "Storefront password settings, service availability, region and exit status.", []collection{
			{"access", singleton(q.ExportStores)},
			{"exit", singleton(q.ExportStoreExit)},
			{"regions", singleton(q.ExportRegionalAssignments)},
		}},
		{"domains.json", "Store hosts, primary and market routing, custom domain setup and merchant origins.", []collection{
			{"hosts", pages(q.ExportDomains)},
			{"verification_tags", pages(q.ExportVerificationTags)},
			{"custom", pages(q.ExportCustomDomains)},
			{"origins", pages(q.ExportInplaceOrigins)},
		}},
		{"markets.json", "Saved markets, inheritance policies and exchange-rate provenance.", []collection{
			{"settings", singleton(q.ExportStoreMarkets)},
		}},
		{"shipping.json", "Shipping options, destination markets, rates and conditions.", []collection{
			{"options", pages(q.ExportShippingOptions)},
		}},
		{"customer-events.json", "Google Tag Manager container, Meta Conversions API settings and the product ID rule.", []collection{
			{"google_tags", singleton(q.ExportGoogleTagContainers)},
			{"meta_conversions", singleton(q.ExportMetaConversionSettings)},
			{"google_offer_ids", singleton(q.ExportGoogleOfferRules)},
		}},
		{"notifications.json", "Notification templates, provider configuration status, delivery outcomes, suppressed addresses and review invitations.", []collection{
			{"provider", singleton(q.ExportNotificationSettings)},
			{"templates", pages(q.ExportNotificationTemplates)},
			{"template_texts", pages(q.ExportNotificationTemplateTexts)},
			{"delivery_history", pages(q.ExportNotificationDeliveries)},
			{"email_feedback", singleton(q.ExportEmailFeedbackSettings)},
			{"suppressions", pages(q.ExportEmailSuppressions)},
			{"reviews", singleton(q.ExportReviewSettings)},
		}},
		{"payments.json", "Store provider bindings, confirmed captures and refund history.", []collection{
			{"connections", pages(q.ExportStorePaymentConnections)},
			{"captures", pages(q.ExportPaymentCaptures)},
			{"refunds", pages(q.ExportPaymentRefunds)},
		}},
		{"integrations.json", "Webhooks and integration key metadata.", []collection{
			{"webhooks", pages(q.ExportApplicationInstallations)},
			{"integration_keys", pages(q.ExportIntegrationTokens)},
			{"external_apps", pages(q.ExportExternalApps)},
		}},
		{"staff.json", "Store membership, staff directory, roles, grants and invitation history.", []collection{
			{"membership", pages(q.ExportMemberships)},
			{"members", pages(q.ExportTeamMembers)},
			{"roles", pages(q.ExportTeamRoles)},
			{"invitations", pages(q.ExportTeamInvitations)},
		}},
		{"audit.json", "Store audit timeline with actor ID, operation, resource type and outcome.", []collection{
			{"events", pages(q.ExportAuditEvents)},
		}},
		{"fonts.json", "Merchant font families, styles and content hashes.", []collection{
			{"families", pages(q.ExportFontFamilies)},
			{"faces", pages(q.ExportFontFaces)},
		}},
		{"theme-history.json", "Theme library, saved revisions, file indexes, origins, publications and schedules.", []collection{
			{"library", pages(q.ExportThemes)},
			{"origins", pages(q.ExportThemeOrigins)},
			{"revisions", pages(q.ExportThemeRevisions)},
			{"files", pages(q.ExportThemeRevisionFiles)},
			{"publication_slots", pages(q.ExportThemePublicationPins)},
			{"publications", pages(q.ExportThemePublications)},
			{"schedules", pages(q.ExportThemeSchedules)},
		}},
		{"media.json", "Published media mirror index, allocated bytes, retention and entitlement.", []collection{
			{"published", pages(q.ExportReadyMedia)},
			{"usage", singleton(q.ExportMediaUsage)},
			{"retention", singleton(q.ExportMerchantMediaRetention)},
		}},
	}
}
