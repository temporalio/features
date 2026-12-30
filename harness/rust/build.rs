use std::{
    env,
    fmt::Write,
    fs,
    path::{Path, PathBuf},
};

fn discover(dir: &Path, sources: &mut Vec<PathBuf>) {
    for entry in fs::read_dir(dir).expect("read feature directory") {
        let entry = entry.expect("read feature entry");
        let path = entry.path();
        if entry.file_type().expect("feature file type").is_dir() {
            discover(&path, sources);
        } else if entry.file_name() == "feature.rs" {
            sources.push(path);
        }
    }
}

fn main() {
    // Locate the repository root containing the feature tree and Rust package.
    let manifest_dir = PathBuf::from(env::var_os("CARGO_MANIFEST_DIR").unwrap());
    let root = manifest_dir
        .ancestors()
        .find(|dir| dir.join("features").is_dir() && dir.join("harness/rust/Cargo.toml").is_file())
        .expect("Rust feature package must be beneath the features repository");
    let feature_dir = root.join("features");
    // Cargo recursively watches the tree, including newly added feature modules.
    println!("cargo:rerun-if-changed={}", feature_dir.display());
    let mut sources = Vec::new();
    discover(&feature_dir, &mut sources);
    sources.sort();
    let mut registry = String::new();
    let mut entries = String::new();
    if env::var_os("CARGO_FEATURE_CROSS_LANGUAGE").is_none() {
        writeln!(
            registry,
            "#[path = {:?}]\nmod search_attributes;",
            feature_dir.join("search_attributes/common.rs")
        )
        .unwrap();
    }
    for (index, source) in sources.into_iter().enumerate() {
        let config = source.parent().unwrap().join("config.json");
        let cross_language = fs::read_to_string(config)
            .ok()
            .and_then(|text| serde_json::from_str::<serde_json::Value>(&text).ok())
            .is_some_and(|config| config["crossLanguage"] == true);
        if cross_language != env::var_os("CARGO_FEATURE_CROSS_LANGUAGE").is_some() {
            continue;
        }
        let key = source
            .parent()
            .unwrap()
            .strip_prefix(&feature_dir)
            .unwrap()
            .components()
            .map(|part| part.as_os_str().to_str().expect("UTF-8 feature path"))
            .collect::<Vec<_>>()
            .join("/");
        let module = format!("feature_{index}");
        writeln!(
            registry,
            "#[path = {:?}]\npub mod {module};",
            source.to_str().unwrap()
        )
        .unwrap();
        writeln!(entries, "        ({key:?}, {module}::feature()),").unwrap();
    }
    write!(
        registry,
        "\npub fn features() -> crate::harness::Registry {{\n    vec![\n{entries}    ]\n}}\n"
    )
    .unwrap();
    fs::write(
        PathBuf::from(env::var_os("OUT_DIR").unwrap()).join("registry.rs"),
        registry,
    )
    .expect("write feature registry");
}
