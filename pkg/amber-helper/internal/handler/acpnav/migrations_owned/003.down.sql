DROP TABLE owned_tool_items;
DROP TRIGGER owned_inline_payload_updated;
DROP TABLE owned_inline_payloads;
UPDATE owned_schema SET version=2 WHERE singleton=1;
