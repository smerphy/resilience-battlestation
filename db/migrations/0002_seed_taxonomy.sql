-- Baseline taxonomy content. Idempotent.

begin;

insert into resource_pillar (code, label) values
  ('customer',         'Customers'),
  ('business_service', 'Business services'),
  ('people',           'People'),
  ('processes',        'Processes'),
  ('technology',       'Technology'),
  ('facilities',       'Facilities'),
  ('information',      'Information'),
  ('third_party',      'Third parties')
on conflict (code) do nothing;

insert into entity_kind (code, pillar, label, freshness_limit) values
  ('customer_segment', 'customer',         'Customer segment',  interval '365 days'),
  ('business_service', 'business_service', 'Business service',  interval '365 days'),
  ('channel',          'business_service', 'Channel',           interval '365 days'),
  ('process',          'processes',        'Process',           interval '180 days'),
  ('team',             'people',           'Team',              interval '90 days'),
  ('role',             'people',           'Role',              interval '180 days'),
  ('person',           'people',           'Person',            interval '90 days'),
  ('application',      'technology',       'Application',       interval '30 days'),
  ('datastore',        'technology',       'Datastore',         interval '30 days'),
  ('compute',          'technology',       'Compute',           interval '7 days'),
  ('network_device',   'technology',       'Network device',    interval '30 days'),
  ('network_segment',  'technology',       'Network segment',   interval '30 days'),
  ('facility',         'facilities',       'Facility',          interval '365 days'),
  ('data_asset',       'information',      'Data asset',        interval '180 days'),
  ('third_party',      'third_party',      'Third party',       interval '180 days')
on conflict (code) do nothing;

insert into relationship_type (code, label, propagates_failure, description) values
  ('consumes',     'Consumes',     true,  'A customer segment uses a business service'),
  ('delivered_by', 'Delivered by', true,  'A business service is delivered by a process or channel'),
  ('depends_on',   'Depends on',   true,  'Generic technical or process dependency'),
  ('runs_on',      'Runs on',      true,  'Hosted on compute, network or a facility'),
  ('operated_by',  'Operated by',  true,  'Needs these people to run'),
  ('supplied_by',  'Supplied by',  true,  'Provided by a third party'),
  ('flows_to',     'Flows to',     false, 'Data moves from source to target'),
  ('owned_by',     'Owned by',     false, 'Accountability, not a runtime dependency')
on conflict (code) do nothing;

insert into tolerance_metric (code, label, unit, description) values
  ('max_duration',          'Maximum tolerable duration',  'seconds',   'Time the service can be disrupted before intolerable harm'),
  ('customers_affected',    'Customers affected',          'customers', 'Number of customers unable to use the service'),
  ('vulnerable_customers',  'Vulnerable customers affected','customers','Number of vulnerable customers unable to use the service'),
  ('transaction_value',     'Transaction value delayed',   'GBP',       'Value of payments or transactions not processed'),
  ('transaction_volume',    'Transaction volume delayed',  'count',     'Number of payments or transactions not processed')
on conflict (code) do nothing;

commit;
