mod metrics;

use rustix::fs::{self, AtFlags, Mode, OFlags};
use serde::Serialize;
use sha2::{Digest, Sha256};
use std::env;
use std::fmt::Write as _;
use std::fs::File;
use std::io::{self, Write};
use std::os::unix::fs::MetadataExt;
use std::path::Path;
use std::time::{Duration, Instant};
use time::{OffsetDateTime, format_description::well_known::Rfc3339};

const OUTPUT: &str = "/run/pier-agent";
const SNAPSHOT: &str = "metrics-v1.json";
const TEMP: &str = ".metrics-v1.tmp";

#[derive(Serialize)]
#[serde(rename_all = "lowercase")]
enum Section<T> {
    Data(T),
    Error(&'static str),
}

impl<T> From<Option<T>> for Section<T> {
    fn from(data: Option<T>) -> Self {
        data.map_or(Self::Error("unavailable"), Self::Data)
    }
}

#[derive(Serialize)]
struct Capabilities<'a> {
    host: Section<metrics::Host>,
    disk: Section<metrics::Disk<'a>>,
}

#[derive(Serialize)]
struct Snapshot<'a> {
    version: u8,
    boot_id: &'a str,
    sequence: u64,
    collected_at: String,
    interval_seconds: f64,
    capabilities: Capabilities<'a>,
}

fn open_output(path: &Path) -> io::Result<File> {
    let dir = File::from(fs::open(
        path,
        OFlags::RDONLY | OFlags::DIRECTORY | OFlags::NOFOLLOW | OFlags::CLOEXEC,
        Mode::empty(),
    )?);
    let info = dir.metadata()?;
    if info.uid() != rustix::process::geteuid().as_raw() || info.mode() & 0o027 != 0 {
        return Err(io::ErrorKind::PermissionDenied.into());
    }
    // A directory lock also protects cleanup of a previous interrupted write.
    dir.try_lock()?;
    match fs::unlinkat(&dir, TEMP, AtFlags::empty()) {
        Ok(()) | Err(rustix::io::Errno::NOENT) => Ok(dir),
        Err(e) => Err(e.into()),
    }
}

fn publish(dir: &File, bytes: &[u8]) -> io::Result<()> {
    let mut out = File::from(fs::openat(
        dir,
        TEMP,
        OFlags::CREATE | OFlags::EXCL | OFlags::WRONLY | OFlags::CLOEXEC | OFlags::NOFOLLOW,
        Mode::RUSR | Mode::WUSR,
    )?);
    out.write_all(bytes)?;
    fs::fchmod(&out, Mode::RUSR | Mode::WUSR | Mode::RGRP)?;
    drop(out);
    fs::renameat(dir, TEMP, dir, SNAPSHOT)?;
    Ok(())
}

fn run() -> Result<(), Box<dyn std::error::Error>> {
    if !cfg!(target_os = "linux") || rustix::process::geteuid().is_root() {
        return Err(io::Error::from(io::ErrorKind::PermissionDenied).into());
    }
    let data_dir = match env::var("PIER_AGENT_DATA_DIR") {
        Ok(value) if Path::new(&value).is_absolute() => value,
        Err(env::VarError::NotPresent) => String::from("/data/pier"),
        _ => return Err(io::Error::from(io::ErrorKind::InvalidInput).into()),
    };
    let ms = match env::var("PIER_AGENT_INTERVAL_MS") {
        Ok(value) => value.parse::<u64>()?,
        Err(env::VarError::NotPresent) => 5000,
        Err(e) => return Err(e.into()),
    };
    if !(250..=10000).contains(&ms) {
        return Err(io::Error::from(io::ErrorKind::InvalidInput).into());
    }
    let interval = Duration::from_millis(ms);
    let dir = open_output(Path::new(OUTPUT))?;
    let mut hash = String::with_capacity(64);
    for byte in Sha256::digest(data_dir.as_bytes()) {
        write!(hash, "{byte:02x}")?;
    }
    let mut random = [0u8; 16];
    getrandom::fill(&mut random).map_err(|_| io::Error::from(io::ErrorKind::Other))?;
    let boot_id = format!("{:032x}", u128::from_be_bytes(random));
    let root = Path::new("/proc");
    let stat = root.join("stat");
    let mut previous = metrics::cpu(&stat);
    let mut last = Instant::now();
    let mut sequence = 0u64;
    let mut bytes = Vec::with_capacity(1024);
    loop {
        std::thread::sleep(interval.saturating_sub(last.elapsed()));
        let current = metrics::cpu(&stat);
        let now = Instant::now();
        let elapsed = now.duration_since(last);
        last = now;
        let before = std::mem::replace(&mut previous, current);
        if elapsed.is_zero() || elapsed > Duration::from_secs(15) {
            continue;
        }
        sequence = sequence
            .checked_add(1)
            .ok_or_else(|| io::Error::from(io::ErrorKind::InvalidData))?;
        let snapshot = Snapshot {
            version: 1,
            boot_id: &boot_id,
            sequence,
            collected_at: OffsetDateTime::now_utc().format(&Rfc3339)?,
            interval_seconds: elapsed.as_secs_f64(),
            capabilities: Capabilities {
                host: metrics::host(root, before, current).into(),
                disk: metrics::disk(&data_dir, &hash).into(),
            },
        };
        bytes.clear();
        serde_json::to_writer(&mut bytes, &snapshot)?;
        publish(&dir, &bytes)?;
    }
}

fn main() -> std::process::ExitCode {
    if run().is_err() {
        eprintln!("pier-agent: collection stopped / coleta interrompida");
        return std::process::ExitCode::FAILURE;
    }
    std::process::ExitCode::SUCCESS
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::fs::{self, DirBuilder};
    use std::os::unix::fs::DirBuilderExt;

    #[test]
    fn only_one_writer_and_atomic_replacement() {
        let mut random = [0; 16];
        getrandom::fill(&mut random).unwrap();
        let path = env::temp_dir().join(format!("pier-test-{:032x}", u128::from_be_bytes(random)));
        DirBuilder::new().mode(0o750).create(&path).unwrap();
        let dir = open_output(&path).unwrap();
        assert!(open_output(&path).is_err());
        publish(&dir, b"first").unwrap();
        let first = File::open(path.join(SNAPSHOT)).unwrap();
        let missing = serde_json::to_vec(&Section::<metrics::Host>::from(None)).unwrap();
        assert_eq!(missing, br#"{"error":"unavailable"}"#);
        publish(&dir, &missing).unwrap();
        let next = fs::metadata(path.join(SNAPSHOT)).unwrap();
        assert_ne!(first.metadata().unwrap().ino(), next.ino());
        assert_eq!(next.mode() & 0o777, 0o640);
        fs::write(path.join(TEMP), b"busy").unwrap();
        assert!(publish(&dir, b"third").is_err());
        assert_eq!(fs::read(path.join(SNAPSHOT)).unwrap(), missing);
        fs::remove_file(path.join(TEMP)).unwrap();
        fs::remove_file(path.join(SNAPSHOT)).unwrap();
        fs::remove_dir(path).unwrap();
    }
}
