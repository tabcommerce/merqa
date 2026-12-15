-- Intake's store check for the apps consumer (application-events.md "Which events are delivered"):
-- active, configured custom applications of the store, in every edition. The view hides their config.

-- name: AppEventApplications :many
SELECT id, topics FROM app_event_applications;
