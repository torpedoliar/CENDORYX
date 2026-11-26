-- Task 23: Remote Control — persist whether AccessibilityService control is enabled on the device.
ALTER TABLE public.device
    ADD COLUMN IF NOT EXISTS control_available boolean NOT NULL DEFAULT false;
