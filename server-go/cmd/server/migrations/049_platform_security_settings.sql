CREATE TABLE platform_security_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    idle_minutes integer NOT NULL CHECK (idle_minutes IN (30,60,120,240)),
    max_hours integer NOT NULL CHECK (max_hours IN (8,12,24)),
    warning_minutes integer NOT NULL CHECK (warning_minutes IN (1,5,10)),
    grace_minutes integer NOT NULL CHECK (grace_minutes IN (1,5,10,15)),
    auto_reconnect boolean NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO platform_security_settings(singleton,idle_minutes,max_hours,warning_minutes,grace_minutes,auto_reconnect)
VALUES(true,120,12,5,5,true);
