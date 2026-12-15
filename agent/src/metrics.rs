use serde::Serialize;
use std::fs::{self, File};
use std::io::{BufRead, BufReader};
use std::path::Path;

#[derive(Debug, Serialize)]
pub struct Host {
    cpu_percent: f64,
    memory_total_bytes: i64,
    memory_available_bytes: i64,
    swap_total_bytes: i64,
    swap_used_bytes: i64,
    uptime_seconds: f64,
    load_average: [f64; 3],
}

#[derive(Debug, Serialize)]
pub struct Disk<'a> {
    data_dir_sha256: &'a str,
    total_bytes: i64,
    used_bytes: i64,
    available_bytes: i64,
}

pub type Cpu = [u64; 8];

pub fn cpu(path: &Path) -> Option<Cpu> {
    // Only the aggregate line. Guest time is already included in user/nice.
    let mut reader = BufReader::with_capacity(1024, File::open(path).ok()?);
    let mut line = String::new();
    reader.read_line(&mut line).ok()?;
    let mut fields = line.split_ascii_whitespace();
    if fields.next()? != "cpu" {
        return None;
    }
    let mut counters = [0; 8];
    for counter in &mut counters {
        *counter = fields.next()?.parse().ok()?;
    }
    Some(counters)
}

fn cpu_percent(before: Cpu, after: Cpu) -> Option<f64> {
    let mut total = 0u64;
    let mut busy = 0u64;
    for (index, (start, end)) in before.into_iter().zip(after).enumerate() {
        let delta = end.checked_sub(start)?;
        total = total.checked_add(delta)?;
        if index != 3 && index != 4 {
            busy += delta;
        }
    }
    (total > 0).then(|| (busy as f64 * 1000.0 / total as f64).round() / 10.0)
}

fn memory(text: &str) -> Option<[i64; 4]> {
    let mut values = [None; 4];
    for line in text.lines() {
        let mut fields = line.split_ascii_whitespace();
        let slot = match fields.next() {
            Some("MemTotal:") => 0,
            Some("MemAvailable:") => 1,
            Some("SwapTotal:") => 2,
            Some("SwapFree:") => 3,
            _ => continue,
        };
        let kb = fields.next()?.parse::<i64>().ok()?;
        if kb < 0 || fields.next()? != "kB" || fields.next().is_some() {
            return None;
        }
        values[slot] = Some(kb.checked_mul(1024)?);
    }
    let [Some(total), Some(available), Some(swap), Some(free)] = values else {
        return None;
    };
    (total > 0 && available <= total && free <= swap).then_some([
        total,
        available,
        swap,
        swap - free,
    ])
}

fn readings<const N: usize>(path: &Path) -> Option<[f64; N]> {
    let text = fs::read_to_string(path).ok()?;
    let mut fields = text.split_ascii_whitespace();
    let mut values = [0.0_f64; N];
    for value in &mut values {
        *value = fields.next()?.parse().ok()?;
        if !value.is_finite() || *value < 0.0 {
            return None;
        }
    }
    Some(values)
}

pub fn host(root: &Path, before: Option<Cpu>, after: Option<Cpu>) -> Option<Host> {
    let cpu_percent = cpu_percent(before?, after?)?;
    let [
        memory_total_bytes,
        memory_available_bytes,
        swap_total_bytes,
        swap_used_bytes,
    ] = memory(&fs::read_to_string(root.join("meminfo")).ok()?)?;
    Some(Host {
        cpu_percent,
        memory_total_bytes,
        memory_available_bytes,
        swap_total_bytes,
        swap_used_bytes,
        uptime_seconds: readings::<1>(&root.join("uptime"))?[0],
        load_average: readings(&root.join("loadavg"))?,
    })
}

pub fn disk<'a>(path: &str, hash: &'a str) -> Option<Disk<'a>> {
    let stat = rustix::fs::statvfs(path).ok()?;
    disk_counts(
        hash,
        stat.f_frsize,
        stat.f_blocks,
        stat.f_bfree,
        stat.f_bavail,
    )
}

fn disk_counts(hash: &str, size: u64, blocks: u64, free: u64, available: u64) -> Option<Disk<'_>> {
    if blocks == 0 || size == 0 || available > free {
        return None;
    }
    let bytes = |n: u64| i64::try_from(n.checked_mul(size)?).ok();
    Some(Disk {
        data_dir_sha256: hash,
        total_bytes: bytes(blocks)?,
        used_bytes: bytes(blocks.checked_sub(free)?)?,
        available_bytes: bytes(available)?,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn shared_linux_fixture() {
        let root = Path::new("protocol/v1/fixtures/proc");
        let h = host(
            root,
            cpu(&root.join("stat.previous")),
            cpu(&root.join("stat")),
        )
        .unwrap();
        assert_eq!(h.cpu_percent, 50.0);
        assert_eq!(h.memory_total_bytes - h.memory_available_bytes, 614400);
        assert_eq!(h.swap_used_bytes, 51200);
        assert_eq!(h.load_average, [0.25, 0.50, 0.75]);
        assert_eq!(h.uptime_seconds, 7200.5);
    }

    #[test]
    fn invalid_and_zero_counters() {
        assert!(cpu_percent([1; 8], [0; 8]).is_none());
        assert!(cpu_percent([0; 8], [0; 8]).is_none());
        assert!(cpu_percent([0; 8], [u64::MAX; 8]).is_none());
        assert_eq!(cpu_percent([0; 8], [0, 0, 0, 1, 0, 0, 0, 0]), Some(0.0));
        let text = include_str!("../protocol/v1/fixtures/proc/meminfo");
        for bad in ["1001", "-1", "9223372036854775807"] {
            assert!(memory(&text.replace("400", bad)).is_none());
        }
        assert_eq!(
            memory(&text.replace("200 kB", "0 kB").replace("150 kB", "0 kB")).unwrap()[3],
            0
        );
        let d = disk_counts("hash", 1024, 1000, 400, 350).unwrap();
        assert_eq!((d.used_bytes, d.available_bytes), (614400, 358400));
        assert!(disk_counts("hash", 1024, 1, 2, 0).is_none());
        assert!(disk_counts("hash", 1024, u64::MAX, 1, 0).is_none());
    }
}
