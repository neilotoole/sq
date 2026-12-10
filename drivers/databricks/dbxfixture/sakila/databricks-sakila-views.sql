-- Sakila for Databricks: views.
--
-- Rewritten from sq's MySQL Sakila views (sakiladb/mysql), keeping each
-- view's columns, aliases, joins and ordering. The differences:
--
--   - GROUP_CONCAT(... ORDER BY ... SEPARATOR s) becomes
--     listagg(..., s) WITHIN GROUP (ORDER BY ...).
--   - Databricks requires every selected, non-aggregated column in GROUP BY.
--     MySQL accepts the narrower GROUP BY because those columns depend on
--     the key; adding them does not change the result.
--   - actor_info's correlated aggregate inside a DISTINCT aggregate becomes
--     a per-actor, per-category subquery.
--
-- Each view must return the same rows as its MySQL counterpart over the same
-- data.

CREATE VIEW actor_info AS
SELECT
  a.actor_id AS actor_id,
  a.first_name AS first_name,
  a.last_name AS last_name,
  listagg(ac.film_info_part, '; ') WITHIN GROUP (ORDER BY ac.category_name) AS film_info
FROM actor a
LEFT JOIN (
  SELECT
    fa.actor_id AS actor_id,
    c.name AS category_name,
    concat(c.name, ': ', listagg(f.title, ', ') WITHIN GROUP (ORDER BY f.title)) AS film_info_part
  FROM film_actor fa
  JOIN film_category fc ON fa.film_id = fc.film_id
  JOIN category c ON fc.category_id = c.category_id
  JOIN film f ON fa.film_id = f.film_id
  GROUP BY fa.actor_id, c.name
) ac ON a.actor_id = ac.actor_id
GROUP BY a.actor_id, a.first_name, a.last_name;

CREATE VIEW customer_list AS
SELECT
  cu.customer_id AS ID,
  concat(cu.first_name, ' ', cu.last_name) AS name,
  a.address AS address,
  a.postal_code AS `zip code`,
  a.phone AS phone,
  city.city AS city,
  country.country AS country,
  if(cu.active, 'active', '') AS notes,
  cu.store_id AS SID
FROM customer cu
JOIN address a ON cu.address_id = a.address_id
JOIN city ON a.city_id = city.city_id
JOIN country ON city.country_id = country.country_id;

CREATE VIEW film_list AS
SELECT
  film.film_id AS FID,
  film.title AS title,
  film.description AS description,
  category.name AS category,
  film.rental_rate AS price,
  film.length AS length,
  film.rating AS rating,
  listagg(concat(actor.first_name, ' ', actor.last_name), ', ')
    WITHIN GROUP (ORDER BY actor.first_name, actor.last_name, actor.actor_id) AS actors
FROM category
LEFT JOIN film_category ON category.category_id = film_category.category_id
LEFT JOIN film ON film_category.film_id = film.film_id
JOIN film_actor ON film.film_id = film_actor.film_id
JOIN actor ON film_actor.actor_id = actor.actor_id
GROUP BY film.film_id, film.title, film.description, category.name, film.rental_rate,
  film.length, film.rating;

CREATE VIEW nicer_but_slower_film_list AS
SELECT
  film.film_id AS FID,
  film.title AS title,
  film.description AS description,
  category.name AS category,
  film.rental_rate AS price,
  film.length AS length,
  film.rating AS rating,
  listagg(
    concat(
      concat(upper(substr(actor.first_name, 1, 1)),
        lower(substr(actor.first_name, 2, length(actor.first_name)))),
      ' ',
      concat(upper(substr(actor.last_name, 1, 1)),
        lower(substr(actor.last_name, 2, length(actor.last_name))))),
    ', ')
    WITHIN GROUP (ORDER BY actor.first_name, actor.last_name, actor.actor_id) AS actors
FROM category
LEFT JOIN film_category ON category.category_id = film_category.category_id
LEFT JOIN film ON film_category.film_id = film.film_id
JOIN film_actor ON film.film_id = film_actor.film_id
JOIN actor ON film_actor.actor_id = actor.actor_id
GROUP BY film.film_id, film.title, film.description, category.name, film.rental_rate,
  film.length, film.rating;

CREATE VIEW sales_by_film_category AS
SELECT
  c.name AS category,
  sum(p.amount) AS total_sales
FROM payment p
JOIN rental r ON p.rental_id = r.rental_id
JOIN inventory i ON r.inventory_id = i.inventory_id
JOIN film f ON i.film_id = f.film_id
JOIN film_category fc ON f.film_id = fc.film_id
JOIN category c ON fc.category_id = c.category_id
GROUP BY c.name
ORDER BY total_sales DESC;

CREATE VIEW sales_by_store AS
SELECT
  concat(c.city, ',', cy.country) AS store,
  concat(m.first_name, ' ', m.last_name) AS manager,
  sum(p.amount) AS total_sales
FROM payment p
JOIN rental r ON p.rental_id = r.rental_id
JOIN inventory i ON r.inventory_id = i.inventory_id
JOIN store s ON i.store_id = s.store_id
JOIN address a ON s.address_id = a.address_id
JOIN city c ON a.city_id = c.city_id
JOIN country cy ON c.country_id = cy.country_id
JOIN staff m ON s.manager_staff_id = m.staff_id
GROUP BY s.store_id, c.city, cy.country, m.first_name, m.last_name
ORDER BY cy.country, c.city;

CREATE VIEW staff_list AS
SELECT
  s.staff_id AS ID,
  concat(s.first_name, ' ', s.last_name) AS name,
  a.address AS address,
  a.postal_code AS `zip code`,
  a.phone AS phone,
  city.city AS city,
  country.country AS country,
  s.store_id AS SID
FROM staff s
JOIN address a ON s.address_id = a.address_id
JOIN city ON a.city_id = city.city_id
JOIN country ON city.country_id = country.country_id;
