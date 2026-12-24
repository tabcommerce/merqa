DROP TRIGGER track_support_receiver ON commerce.support_wake;
DROP FUNCTION commerce.track_support_receiver();
DROP TRIGGER track_support_wait ON commerce.support_conversations;
DROP FUNCTION commerce.track_support_wait();
DROP TABLE commerce.support_duty_tokens, commerce.support_waiting, commerce.support_duty_receipts, commerce.support_duty;
