-- Sakila for Databricks: tables.
--
-- Ported from sq's MySQL Sakila (the sakiladb/mysql image), which is the
-- reference. Column order, nullability and primary keys follow it. Types
-- follow the mapping in the design spec: unsigned integers map to the
-- smallest signed type that holds their range, year to INT, tinyint(1)
-- (BOOLEAN) to BOOLEAN, text to STRING, blob to BINARY, timestamp and
-- datetime to TIMESTAMP_NTZ, enum (film.rating) to VARCHAR(5) and set
-- (film.special_features) to ARRAY<STRING>.
--
-- Databricks differences: no indexes, no column defaults, primary keys are
-- informational and unnamed (Databricks names them <table>_pk). Foreign keys
-- and CHECK constraints are added after the data, by
-- databricks-sakila-constraints.sql.
--
-- Statements use unqualified names: the fixture sets the catalog and schema.

CREATE TABLE actor (
  actor_id INT NOT NULL,
  first_name VARCHAR(45) NOT NULL,
  last_name VARCHAR(45) NOT NULL,
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (actor_id)
);

CREATE TABLE address (
  address_id INT NOT NULL,
  address VARCHAR(50) NOT NULL,
  address2 VARCHAR(50),
  district VARCHAR(20) NOT NULL,
  city_id INT NOT NULL,
  postal_code VARCHAR(10),
  phone VARCHAR(20) NOT NULL,
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (address_id)
);

CREATE TABLE category (
  category_id SMALLINT NOT NULL,
  name VARCHAR(25) NOT NULL,
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (category_id)
);

CREATE TABLE city (
  city_id INT NOT NULL,
  city VARCHAR(50) NOT NULL,
  country_id INT NOT NULL,
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (city_id)
);

CREATE TABLE country (
  country_id INT NOT NULL,
  country VARCHAR(50) NOT NULL,
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (country_id)
);

CREATE TABLE customer (
  customer_id INT NOT NULL,
  store_id SMALLINT NOT NULL,
  first_name VARCHAR(45) NOT NULL,
  last_name VARCHAR(45) NOT NULL,
  email VARCHAR(50),
  address_id INT NOT NULL,
  active BOOLEAN NOT NULL,
  create_date TIMESTAMP_NTZ NOT NULL,
  last_update TIMESTAMP_NTZ,
  PRIMARY KEY (customer_id)
);

CREATE TABLE film (
  film_id INT NOT NULL,
  title VARCHAR(128) NOT NULL,
  description STRING,
  release_year INT,
  language_id SMALLINT NOT NULL,
  original_language_id SMALLINT,
  rental_duration SMALLINT NOT NULL,
  rental_rate DECIMAL(4,2) NOT NULL,
  length INT,
  replacement_cost DECIMAL(5,2) NOT NULL,
  rating VARCHAR(5),
  special_features ARRAY<STRING>,
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (film_id)
);

CREATE TABLE film_actor (
  actor_id INT NOT NULL,
  film_id INT NOT NULL,
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (actor_id, film_id)
);

CREATE TABLE film_category (
  film_id INT NOT NULL,
  category_id SMALLINT NOT NULL,
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (film_id, category_id)
);

CREATE TABLE film_text (
  film_id SMALLINT NOT NULL,
  title VARCHAR(255) NOT NULL,
  description STRING,
  PRIMARY KEY (film_id)
);

CREATE TABLE inventory (
  inventory_id INT NOT NULL,
  film_id INT NOT NULL,
  store_id SMALLINT NOT NULL,
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (inventory_id)
);

CREATE TABLE language (
  language_id SMALLINT NOT NULL,
  name CHAR(20) NOT NULL,
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (language_id)
);

CREATE TABLE payment (
  payment_id INT NOT NULL,
  customer_id INT NOT NULL,
  staff_id SMALLINT NOT NULL,
  rental_id INT,
  amount DECIMAL(5,2) NOT NULL,
  payment_date TIMESTAMP_NTZ NOT NULL,
  last_update TIMESTAMP_NTZ,
  PRIMARY KEY (payment_id)
);

CREATE TABLE rental (
  rental_id INT NOT NULL,
  rental_date TIMESTAMP_NTZ NOT NULL,
  inventory_id INT NOT NULL,
  customer_id INT NOT NULL,
  return_date TIMESTAMP_NTZ,
  staff_id SMALLINT NOT NULL,
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (rental_id)
);

CREATE TABLE staff (
  staff_id SMALLINT NOT NULL,
  first_name VARCHAR(45) NOT NULL,
  last_name VARCHAR(45) NOT NULL,
  address_id INT NOT NULL,
  picture BINARY,
  email VARCHAR(50),
  store_id SMALLINT NOT NULL,
  active BOOLEAN NOT NULL,
  username VARCHAR(16) NOT NULL,
  password VARCHAR(40),
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (staff_id)
);

CREATE TABLE store (
  store_id SMALLINT NOT NULL,
  manager_staff_id SMALLINT NOT NULL,
  address_id INT NOT NULL,
  last_update TIMESTAMP_NTZ NOT NULL,
  PRIMARY KEY (store_id)
);
