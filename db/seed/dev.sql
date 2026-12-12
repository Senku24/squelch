-- Dev seed for Squelch (idempotent)
-- US: KSFO, KJFK, KORD, KDFW, KATL (live feeds)
-- CA: CYYZ (pending_legal feeds)
-- UK/IN: EGLL, VABB, VIDP (no feeds ever)

INSERT INTO airport (icao, iata, name, city, market, lat, lon, elevation_ft, has_detailed_map) VALUES
  ('KSFO', 'SFO', 'San Francisco International Airport', 'San Francisco', 'US', 37.6213, -122.3790, 13, true),
  ('KJFK', 'JFK', 'John F. Kennedy International Airport', 'New York', 'US', 40.6413, -73.7781, 13, true),
  ('KORD', 'ORD', 'O''Hare International Airport', 'Chicago', 'US', 41.9742, -87.9073, 680, true),
  ('KDFW', 'DFW', 'Dallas/Fort Worth International Airport', 'Dallas-Fort Worth', 'US', 32.8998, -97.0403, 607, true),
  ('KATL', 'ATL', 'Hartsfield-Jackson Atlanta International Airport', 'Atlanta', 'US', 33.6407, -84.4277, 1026, true),
  ('CYYZ', 'YYZ', 'Toronto Pearson International Airport', 'Toronto', 'CA', 43.6777, -79.6248, 569, true),
  ('EGLL', 'LHR', 'Heathrow Airport', 'London', 'UK', 51.4700, -0.4543, 83, true),
  ('VABB', 'BOM', 'Chhatrapati Shivaji Maharaj International Airport', 'Mumbai', 'IN', 19.0896, 72.8656, 39, true),
  ('VIDP', 'DEL', 'Indira Gandhi International Airport', 'Delhi', 'IN', 28.5562, 77.1000, 777, true)
ON CONFLICT (icao) DO NOTHING;

-- Facilities (airports, TRACON, ARTCC/ACC)
INSERT INTO facility (id, kind, ident, name, airport_icao, market, geometry_geojson) VALUES
  ('10000000-0000-7000-8000-000000000001', 'airport', 'KSFO', 'San Francisco Intl', 'KSFO', 'US', '{"type":"Point","coordinates":[-122.3790,37.6213],"radius_nm":5}'::jsonb),
  ('10000000-0000-7000-8000-000000000002', 'tracon', 'NCT', 'NorCal Approach', 'KSFO', 'US', '{"type":"Circle","center":[-122.3790,37.6213],"radius_nm":60,"min_alt_ft":2500,"max_alt_ft":18000}'::jsonb),
  ('10000000-0000-7000-8000-000000000003', 'artcc', 'ZOA', 'Oakland Center', NULL, 'US', '{"type":"Polygon","coordinates":[[[-125.0,35.0],[-119.0,35.0],[-119.0,42.0],[-125.0,42.0],[-125.0,35.0]]],"min_alt_ft":18000,"max_alt_ft":60000}'::jsonb),
  ('10000000-0000-7000-8000-000000000004', 'airport', 'KJFK', 'John F Kennedy Intl', 'KJFK', 'US', '{"type":"Point","coordinates":[-73.7781,40.6413],"radius_nm":5}'::jsonb),
  ('10000000-0000-7000-8000-000000000005', 'airport', 'KORD', 'Chicago O''Hare Intl', 'KORD', 'US', '{"type":"Point","coordinates":[-87.9073,41.9742],"radius_nm":5}'::jsonb),
  ('10000000-0000-7000-8000-000000000006', 'airport', 'KDFW', 'Dallas/Fort Worth Intl', 'KDFW', 'US', '{"type":"Point","coordinates":[-97.0403,32.8998],"radius_nm":5}'::jsonb),
  ('10000000-0000-7000-8000-000000000007', 'airport', 'KATL', 'Atlanta Intl', 'KATL', 'US', '{"type":"Point","coordinates":[-84.4277,33.6407],"radius_nm":5}'::jsonb),
  ('10000000-0000-7000-8000-000000000008', 'airport', 'CYYZ', 'Toronto Pearson Intl', 'CYYZ', 'CA', '{"type":"Point","coordinates":[-79.6248,43.6777],"radius_nm":5}'::jsonb),
  ('10000000-0000-7000-8000-000000000009', 'acc', 'CZYZ', 'Toronto ACC', NULL, 'CA', '{"type":"Polygon","coordinates":[[[-83.0,42.0],[-75.0,42.0],[-75.0,46.0],[-83.0,46.0],[-83.0,42.0]]],"min_alt_ft":18000,"max_alt_ft":60000}'::jsonb)
ON CONFLICT (id) DO NOTHING;

-- Receivers (dev simulator). cert_fingerprint = SHA-256 of the DEV-ONLY deterministic client certs
-- from packages/edgekit/devpki (`simulator certs` prints them). Never valid in production.
INSERT INTO receiver (id, site_name, cert_fingerprint, status, lat, lon) VALUES
  ('20000000-0000-7000-8000-000000000001', 'ksfo-sim-01', '38f2a587b2b93a93ed45c274693ffcc3e170d127217abbcd04a413b082ec3dfe', 'active', 37.6213, -122.3790),
  ('20000000-0000-7000-8000-000000000002', 'kjfk-sim-01', '22519c4917d44ea85eeddf8148e48fa199a3a124c5a4e914c1ec8770e9462990', 'active', 40.6413, -73.7781),
  ('20000000-0000-7000-8000-000000000003', 'kord-sim-01', 'db1cd3dd126d55c422bc324aab537e9a559cdb69c178bbb448e62ea7360b13f3', 'active', 41.9742, -87.9073),
  ('20000000-0000-7000-8000-000000000004', 'kdfw-sim-01', '1aaeb66fc57f4152a4879af87a60f911517c0264f1e60cbc428501816e1eedc8', 'active', 32.8998, -97.0403),
  ('20000000-0000-7000-8000-000000000005', 'katl-sim-01', '8505ae24711d2b3c710bb838c513e1d88afd91e0357320ea5dbd51bc56ae2e6a', 'active', 33.6407, -84.4277),
  ('20000000-0000-7000-8000-000000000006', 'cyyz-sim-01', '4273235d0c84bc1690c58cf03346a8465631cfd11e157c2df9aa92c0c6cb9f73', 'provisioned', 43.6777, -79.6248)
ON CONFLICT (id) DO UPDATE SET cert_fingerprint = EXCLUDED.cert_fingerprint;

-- Feeds: US = live, CA = pending_legal, UK/IN = NEVER created
INSERT INTO feed (id, facility_id, kind, label, frequency_khz, receiver_id, market, legal_status) VALUES
  ('0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b', '10000000-0000-7000-8000-000000000001', 'tower', 'SFO Tower', 120500, '20000000-0000-7000-8000-000000000001', 'US', 'live'),
  ('30000000-0000-7000-8000-000000000002', '10000000-0000-7000-8000-000000000001', 'ground', 'SFO Ground', 121800, '20000000-0000-7000-8000-000000000001', 'US', 'live'),
  ('30000000-0000-7000-8000-000000000003', '10000000-0000-7000-8000-000000000002', 'approach', 'NorCal Approach', 135650, '20000000-0000-7000-8000-000000000001', 'US', 'live'),
  ('30000000-0000-7000-8000-000000000004', '10000000-0000-7000-8000-000000000001', 'atis', 'SFO ATIS', 118850, '20000000-0000-7000-8000-000000000001', 'US', 'live'),
  ('30000000-0000-7000-8000-000000000005', '10000000-0000-7000-8000-000000000003', 'center', 'Oakland Center', 132800, '20000000-0000-7000-8000-000000000001', 'US', 'live'),
  ('30000000-0000-7000-8000-000000000006', '10000000-0000-7000-8000-000000000004', 'tower', 'JFK Tower', 119100, '20000000-0000-7000-8000-000000000002', 'US', 'live'),
  ('30000000-0000-7000-8000-000000000007', '10000000-0000-7000-8000-000000000005', 'tower', 'ORD Tower', 120750, '20000000-0000-7000-8000-000000000003', 'US', 'live'),
  ('30000000-0000-7000-8000-000000000008', '10000000-0000-7000-8000-000000000006', 'tower', 'DFW Tower', 126550, '20000000-0000-7000-8000-000000000004', 'US', 'live'),
  ('30000000-0000-7000-8000-000000000009', '10000000-0000-7000-8000-000000000007', 'tower', 'ATL Tower', 119100, '20000000-0000-7000-8000-000000000005', 'US', 'live'),
  ('30000000-0000-7000-8000-000000000010', '10000000-0000-7000-8000-000000000008', 'tower', 'YYZ Tower', 118700, '20000000-0000-7000-8000-000000000006', 'CA', 'pending_legal')
ON CONFLICT (id) DO NOTHING;

INSERT INTO feed_status (feed_id, state, last_packet_at, squelch_duty, snr_db) VALUES
  ('0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b', 'live', now(), 0.22, 19.5),
  ('30000000-0000-7000-8000-000000000002', 'live', now(), 0.18, 21.0),
  ('30000000-0000-7000-8000-000000000003', 'live', now(), 0.30, 17.5),
  ('30000000-0000-7000-8000-000000000004', 'live', now(), 0.95, 24.0),
  ('30000000-0000-7000-8000-000000000005', 'live', now(), 0.14, 16.0),
  ('30000000-0000-7000-8000-000000000006', 'live', now(), 0.25, 20.0),
  ('30000000-0000-7000-8000-000000000007', 'live', now(), 0.20, 18.0),
  ('30000000-0000-7000-8000-000000000008', 'live', now(), 0.19, 19.0),
  ('30000000-0000-7000-8000-000000000009', 'live', now(), 0.21, 18.5),
  ('30000000-0000-7000-8000-000000000010', 'offline', NULL, NULL, NULL)
ON CONFLICT (feed_id) DO NOTHING;

-- One admin user
INSERT INTO app_user (id, device_id, account_sub, email, market, home_feed_id) VALUES
  ('40000000-0000-7000-8000-000000000001', 'admin-dev-device-0001', 'admin-sso-0001', 'admin@squelch.example', 'US', '0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b')
ON CONFLICT (id) DO NOTHING;

-- Feature flags & thresholds
INSERT INTO flag (key, value) VALUES
  ('free_delay_seconds', '60'::jsonb),
  ('free_replays_per_day', '3'::jsonb),
  ('follow_free_seconds', '120'::jsonb),
  ('attr_min', '0.75'::jsonb),
  ('attr_margin', '0.20'::jsonb),
  ('paywall_headline', '"Hear it live, not a minute late"'::jsonb),
  ('paywall_offering_id', '"default"'::jsonb),
  ('paywall_preselected_product', '"annual"'::jsonb),
  ('daily_push_cap', '5'::jsonb)
ON CONFLICT (key) DO NOTHING;

-- Sample Learn ATC lessons
INSERT INTO lesson (id, edition, track, ordinal, title, free, content) VALUES
  ('us-sfo-01-landing', 'US', 'approach-and-landing', 1, 'Cleared to land at San Francisco', true,
   '{"airport":"KSFO","lines":[{"speaker":"United 2209","role":"pilot","voice":"pilot_us_male_1","text":"San Francisco Tower, United 2209, 6 mile final, runway 28 left."},{"speaker":"SFO Tower","role":"atc","voice":"atc_us_female_1","text":"United 2209, San Francisco Tower, runway 28 left, cleared to land, wind 240 at 12."},{"quiz":{"prompt":"What must United 2209 read back?","choices":["Runway 28 left, cleared to land, United 2209.","Wind 240 at 12, United 2209.","Roger, United 2209."],"answer_index":0}},{"speaker":"United 2209","role":"pilot","voice":"pilot_us_male_1","text":"Runway 28 left, cleared to land, United 2209."}]}'::jsonb),
  ('in-bom-01-pushback', 'IN', 'pushback-to-takeoff', 3, 'Pushback to takeoff at Mumbai', false,
   '{"airport":"VABB","lines":[{"speaker":"Air India 101","role":"pilot","voice":"pilot_in_male_1","text":"Mumbai Ground, Air India 101, stand 42, request pushback."},{"speaker":"Mumbai Ground","role":"atc","voice":"atc_in_female_1","text":"Air India 101, pushback approved, face west."},{"quiz":{"prompt":"What does the pilot read back?","choices":["Pushback approved, facing west, Air India 101.","Cleared for takeoff, Air India 101.","Taxi to holding point, Air India 101."],"answer_index":0}},{"speaker":"Air India 101","role":"pilot","voice":"pilot_in_male_1","text":"Pushback approved, facing west, Air India 101."},{"speaker":"Air India 101","role":"pilot","voice":"pilot_in_male_1","text":"Air India 101, request taxi."},{"speaker":"Mumbai Ground","role":"atc","voice":"atc_in_female_1","text":"Air India 101, taxi to holding point runway 27 via November, Alpha."}]}'::jsonb)
ON CONFLICT (id) DO NOTHING;

-- Aircraft registry rows for the simulator's aircraft (type and ADS-B emitter category for the map).
INSERT INTO aircraft (icao24, registration, type_code, operator_icao, category) VALUES
  ('a4c2f1', NULL, 'B738', 'UAL', 'A3'),
  ('a4c8e3', NULL, 'B39M', 'UAL', 'A3'),
  ('a9e3b2', NULL, 'B737', 'SWA', 'A3'),
  ('a1f07c', NULL, 'A321', 'ASA', 'A3'),
  ('ac5d19', NULL, 'E75L', 'SKW', 'A3'),
  ('a37b8e', NULL, 'B739', 'DAL', 'A3'),
  ('a0d4c6', NULL, 'A21N', 'AAL', 'A3'),
  ('a81c3e', 'N617XY', 'C172', NULL, 'A1')
ON CONFLICT (icao24) DO NOTHING;

-- Block list: the simulator's private Cessna is on the FAA LADD list. Ingest and fusion drop it
-- before storage; the API never returns it (WP7 acceptance).
INSERT INTO blocked_aircraft (id, icao24, registration, source) VALUES
  ('40000000-0000-7000-8000-000000000001', 'a81c3e', NULL, 'ladd')
ON CONFLICT DO NOTHING;

-- WP12 search: airline telephony (mirrors data/telephony.csv; services/api cmd/contentload keeps it
-- in sync in other environments) so "UA 574" maps to UAL574.
INSERT INTO airline (icao, iata, telephony, country) VALUES
  ('UAL', 'UA', 'UNITED', 'US'),
  ('DAL', 'DL', 'DELTA', 'US'),
  ('AAL', 'AA', 'AMERICAN', 'US'),
  ('SWA', 'WN', 'SOUTHWEST', 'US'),
  ('ASA', 'AS', 'ALASKA', 'US'),
  ('JBU', 'B6', 'JETBLUE', 'US'),
  ('NKS', 'NK', 'SPIRIT WINGS', 'US'),
  ('FFT', 'F9', 'FRONTIER FLIGHT', 'US'),
  ('SKW', 'OO', 'SKYWEST', 'US'),
  ('RPA', 'YX', 'REPUBLIC', 'US'),
  ('ENY', 'MQ', 'ENVOY', 'US'),
  ('FDX', 'FX', 'FEDEX', 'US'),
  ('UPS', '5X', 'UPS', 'US'),
  ('HAL', 'HA', 'HAWAIIAN', 'US'),
  ('ACA', 'AC', 'AIR CANADA', 'CA'),
  ('JZA', 'QK', 'JAZZ', 'CA'),
  ('WJA', 'WS', 'WESTJET', 'CA'),
  ('POE', 'PD', 'PORTER', 'CA'),
  ('BAW', 'BA', 'SPEEDBIRD', 'UK'),
  ('EIN', 'EI', 'SHAMROCK', 'IE'),
  ('VIR', 'VS', 'VIRGIN', 'UK'),
  ('EZY', 'U2', 'EASY', 'UK'),
  ('AIC', 'AI', 'AIR INDIA', 'IN'),
  ('IGO', '6E', 'IFLY', 'IN'),
  ('AKJ', 'QP', 'AKASA AIR', 'IN'),
  ('DLH', 'LH', 'LUFTHANSA', 'DE'),
  ('UAE', 'EK', 'EMIRATES', 'AE')
ON CONFLICT (icao) DO UPDATE SET iata = EXCLUDED.iata, telephony = EXCLUDED.telephony, country = EXCLUDED.country;

-- WP12 search acceptance: N37513 is a United Boeing 737 (airline-operated, not blocked).
INSERT INTO aircraft (icao24, registration, type_code, operator_icao, category) VALUES
  ('a48c1e', 'N37513', 'B739', 'UAL', 'A3')
ON CONFLICT (icao24) DO NOTHING;

-- Facility geometry for AutoSwitch (WP11): same as data/facilities/*.json (load changes with
-- `go run ./services/api/cmd/facilities`). NorCal reaches the surface so approach covers final.
UPDATE facility SET geometry_geojson = '{"type":"Point","coordinates":[-79.6248,43.6777],"radius_nm":5,"surface_radius_nm":2,"frequencies":[{"kind":"tower","label":"YYZ Tower","frequency_khz":118700}]}'::jsonb WHERE kind = 'airport' AND ident = 'CYYZ';
UPDATE facility SET geometry_geojson = '{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"name":"Toronto Centre","min_alt_ft":0,"max_alt_ft":60000,"frequency_khz":134150,"feed_kind":"center"},"geometry":{"type":"Polygon","coordinates":[[[-83.0,42.0],[-75.0,42.0],[-75.0,46.0],[-83.0,46.0],[-83.0,42.0]]]}}]}'::jsonb WHERE kind = 'acc' AND ident = 'CZYZ';
UPDATE facility SET geometry_geojson = '{"type":"Point","coordinates":[-84.4277,33.6407],"radius_nm":5,"surface_radius_nm":2,"frequencies":[{"kind":"tower","label":"ATL Tower","frequency_khz":119100}]}'::jsonb WHERE kind = 'airport' AND ident = 'KATL';
UPDATE facility SET geometry_geojson = '{"type":"Point","coordinates":[-97.0403,32.8998],"radius_nm":5,"surface_radius_nm":2,"frequencies":[{"kind":"tower","label":"DFW Tower","frequency_khz":126550}]}'::jsonb WHERE kind = 'airport' AND ident = 'KDFW';
UPDATE facility SET geometry_geojson = '{"type":"Point","coordinates":[-73.7781,40.6413],"radius_nm":5,"surface_radius_nm":2,"frequencies":[{"kind":"tower","label":"JFK Tower","frequency_khz":119100}]}'::jsonb WHERE kind = 'airport' AND ident = 'KJFK';
UPDATE facility SET geometry_geojson = '{"type":"Point","coordinates":[-87.9073,41.9742],"radius_nm":5,"surface_radius_nm":2,"frequencies":[{"kind":"tower","label":"ORD Tower","frequency_khz":120750}]}'::jsonb WHERE kind = 'airport' AND ident = 'KORD';
UPDATE facility SET geometry_geojson = '{"type":"Point","coordinates":[-122.379,37.6213],"radius_nm":5,"tower_ceiling_agl_ft":2500,"surface":[[-122.395,37.605],[-122.355,37.605],[-122.355,37.635],[-122.395,37.635],[-122.395,37.605]],"frequencies":[{"kind":"tower","label":"SFO Tower","frequency_khz":120500},{"kind":"ground","label":"SFO Ground","frequency_khz":121800},{"kind":"clearance","label":"SFO Clearance","frequency_khz":118200},{"kind":"atis","label":"SFO ATIS","frequency_khz":118850}]}'::jsonb WHERE kind = 'airport' AND ident = 'KSFO';
UPDATE facility SET geometry_geojson = '{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"name":"NorCal Approach SFO","min_alt_ft":0,"max_alt_ft":18000,"frequency_khz":135650,"feed_kind":"approach"},"geometry":{"type":"Polygon","coordinates":[[[-122.9,37.2],[-121.7,37.2],[-121.7,38.1],[-122.9,38.1],[-122.9,37.2]]]}}]}'::jsonb WHERE kind = 'tracon' AND ident = 'NCT';
UPDATE facility SET geometry_geojson = '{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"name":"Oakland Center sector 33","min_alt_ft":0,"max_alt_ft":60000,"frequency_khz":132800,"feed_kind":"center"},"geometry":{"type":"Polygon","coordinates":[[[-125.0,35.0],[-119.0,35.0],[-119.0,38.5],[-125.0,38.5],[-125.0,35.0]]]}},{"type":"Feature","properties":{"name":"Oakland Center sector 14","min_alt_ft":0,"max_alt_ft":60000,"frequency_khz":133500,"feed_kind":"center"},"geometry":{"type":"Polygon","coordinates":[[[-125.0,38.5],[-119.0,38.5],[-119.0,42.0],[-125.0,42.0],[-125.0,38.5]]]}}]}'::jsonb WHERE kind = 'artcc' AND ident = 'ZOA';
