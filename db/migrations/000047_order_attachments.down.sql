ALTER TABLE commerce.order_attachments ADD CHECK(false);
DROP VIEW commerce.shared_attachments;
DROP TABLE commerce.order_attachments;
