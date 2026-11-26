CREATE TABLE orders(id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, address jsonb NOT NULL);
INSERT INTO orders(address) SELECT jsonb_build_object('city','City '||i,'zip','R3C') FROM generate_series(1,20000) i;
ALTER TABLE orders ADD COLUMN city text, ADD COLUMN zip text;
CREATE TABLE migration(singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton), last_id bigint NOT NULL DEFAULT 0, structured_reads boolean NOT NULL DEFAULT false);
INSERT INTO migration DEFAULT VALUES;
CREATE FUNCTION sync_addresses() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='INSERT' OR NEW.address IS DISTINCT FROM OLD.address THEN
   NEW.city:=NEW.address->>'city'; NEW.zip:=NEW.address->>'zip';
 ELSIF NEW.city IS DISTINCT FROM OLD.city OR NEW.zip IS DISTINCT FROM OLD.zip THEN
   NEW.address:=jsonb_build_object('city',NEW.city,'zip',NEW.zip);
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER compatible_address BEFORE INSERT OR UPDATE ON orders FOR EACH ROW EXECUTE FUNCTION sync_addresses();

