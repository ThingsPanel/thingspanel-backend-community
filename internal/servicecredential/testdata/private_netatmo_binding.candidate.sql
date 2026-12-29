-- REVIEW ONLY: explicit user-authorized native binding; never infer consent
-- from a generic or legacy ledger row. Delete the marker with the device.
CREATE TABLE public.service_access_netatmo_binding (
 access_id varchar(36) PRIMARY KEY REFERENCES public.service_access(id) ON DELETE CASCADE,
 tenant_id varchar(36) NOT NULL,
 device_id varchar(36) NOT NULL UNIQUE REFERENCES public.devices(id) ON DELETE CASCADE,
 external_number varchar(40) NOT NULL,
 FOREIGN KEY(access_id) REFERENCES public.service_access_netatmo_connect(access_id) ON DELETE CASCADE
);
