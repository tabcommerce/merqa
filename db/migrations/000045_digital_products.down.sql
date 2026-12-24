ALTER TABLE commerce.digital_files ADD CHECK(false);
ALTER TABLE commerce.digital_offers ADD CHECK(false);
DROP VIEW commerce.download_access;
DROP TABLE commerce.download_events, commerce.download_grants, commerce.digital_offers, commerce.digital_files;
